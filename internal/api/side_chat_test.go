package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remoteaccess"
	"botsteam/internal/store"
)

type sideFixture struct {
	server  *api.Server
	db      *store.Store
	remote  *remoteaccess.Manager
	root    string
	req     engine.SideChatRequest
	runtime chan string
}

func newSideFixture(t *testing.T, model http.HandlerFunc) *sideFixture {
	t.Helper()
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		pi, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	if _, err := os.Stat(pi); err != nil && model != nil {
		t.Skip("bundled Pi unavailable")
	}
	f := &sideFixture{root: evalSymlinks(t, t.TempDir()), runtime: make(chan string, 4)}
	ctx := t.Context()
	data := filepath.Join(f.root, "private")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(data, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	f.db = db
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.Mode, p.DefaultEmployeeID, p.RootPath = core.ModeDirect, "bot_frontend", f.root
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	bot, err := db.GetEmployee(ctx, p.DefaultEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	bot.ProviderID, bot.ModelID, bot.ThinkingLevel = "fixture", "m", "off"
	bot.ToolCapabilities = []string{"files"}
	if err = db.UpsertEmployee(ctx, bot); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConversation(ctx, p.ID, "side")
	if err != nil {
		t.Fatal(err)
	}
	f.req = engine.SideChatRequest{SideChatTarget: engine.SideChatTarget{ProjectID: p.ID, Channel: core.ChannelProject, AssignedEmployeeID: bot.ID, ConversationID: c.ID, RequestID: core.NewID("side")}, Mode: core.ModeDirect, Question: "private-question"}
	f.remote, err = remoteaccess.New(filepath.Join(data, "remote.json"))
	if err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, func(permissions.Request) { t.Error("unexpected approval or audit") })
	if err = broker.LoadPolicies(filepath.Join(data, "policy.json"), db); err != nil {
		t.Fatal(err)
	}
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: f.root, Capabilities: []string{"file_read"}}); err != nil {
		t.Fatal(err)
	}
	bridge := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/runtime/side-chat-ready" {
			f.runtime <- r.Header.Get("Authorization")
		}
		f.server.ServeHTTP(w, r)
	}))
	agent := t.TempDir()
	if model != nil {
		upstream := httptest.NewServer(model)
		t.Cleanup(upstream.Close)
		models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"m","contextWindow":32768,"maxTokens":1024}]}}}`, upstream.URL+"/v1")
		if err = os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		pi = "/missing/side-chat-pi"
	}
	ext, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	eng := engine.NewEngine(db, engine.Options{MaxConcurrentRuns: 1, PiPath: pi, AgentDir: agent, SideChat: &engine.SideChatHost{Broker: broker, BridgeURL: "http://" + bridge.Listener.Addr().String() + "/api/runtime", ExtensionPath: ext}})
	f.server = api.NewServer(db, eng, nil, f.root)
	f.server.ConfigureServices(api.Services{DataDir: data, Permissions: broker, RemoteAccess: f.remote})
	bridge.Start()
	t.Cleanup(bridge.Close)
	t.Cleanup(func() {
		if err := eng.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return f
}
func sideJSON(v any) string { raw, _ := json.Marshal(v); return string(raw) }
func (f *sideFixture) local(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+f.server.LoginToken())
	r.Header.Set("Content-Type", "application/json")
	return r
}
func (f *sideFixture) post(body string) *httptest.ResponseRecorder {
	return serve(f.server, f.local("POST", "/api/side-chat", body))
}
func (f *sideFixture) status() string {
	q := f.req
	return "/api/side-chat/status?" + url.Values{"project_id": {q.ProjectID}, "channel": {q.Channel}, "conversation_id": {q.ConversationID}, "assigned_employee_id": {q.AssignedEmployeeID}, "request_id": {q.RequestID}}.Encode()
}
func TestSideChatCoordinatorForkHTTP(t *testing.T) {
	f := newSideFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"id":"fixture","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"fork-answer"},"finish_reason":"stop"}]}`)
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	})
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := f.db.GetProject(ctx, f.req.ProjectID)
	must(err)
	p.LeaderEmployeeID = "bot_leader"
	must(f.db.UpsertProject(ctx, p))
	leader, err := f.db.GetEmployee(ctx, p.LeaderEmployeeID)
	must(err)
	leader.ProviderID, leader.ModelID, leader.ThinkingLevel = "fixture", "m", "off"
	must(f.db.UpsertEmployee(ctx, leader))
	// CommitFork normally projects a root. Exercise a persisted binding with no remaining turns.
	db, err := sql.Open("sqlite3", filepath.Join(f.root, "private", "test.db"))
	must(err)
	defer db.Close()
	_, err = db.Exec(`INSERT INTO conversation_forks(conversation_id,employee_id,source_task_id,source_event_id,source_conversation_id,request_id,seed_directory,seed_session_id,seed_sha256) VALUES(?,?,'source',1,'','key','c-fork','bt-fork',?)`, f.req.ConversationID, leader.ID, strings.Repeat("b", 64))
	must(err)
	f.req.AssignedEmployeeID = leader.ID
	for _, turns := range []int{0, 2} {
		for i := 0; i < turns; i++ {
			task := &core.Task{ID: core.NewID("task"), ProjectID: p.ID, ConversationID: f.req.ConversationID, Channel: core.ChannelProject, AssignedEmployeeID: leader.ID, Mode: core.ModeDirect, Title: "branch"}
			must(f.db.CreateTask(ctx, task))
			must(f.db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
		}
		w := serve(f.server, f.local("GET", "/api/conversations/"+f.req.ConversationID+"?project_id="+p.ID, ""))
		var c core.Conversation
		must(json.Unmarshal(w.Body.Bytes(), &c))
		if !c.Forked || c.ForkEmployeeID != leader.ID || c.TurnCount != turns {
			t.Fatal(w.Code, w.Body.String())
		}
		f.req.RequestID = core.NewID("side")
		w = serve(f.server, f.local("GET", f.status(), ""))
		var status engine.SideChatStatus
		must(json.Unmarshal(w.Body.Bytes(), &status))
		if !status.Available || status.Mode != core.ModeDirect {
			t.Fatal(w.Code, w.Body.String())
		}
		f.req.Mode = status.Mode
		w = f.post(sideJSON(f.req))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "event: done") || !strings.Contains(w.Body.String(), `"answer":"fork-answer"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestSideChatStrictAdmission(t *testing.T) {
	f := newSideFixture(t, nil)
	body := sideJSON(f.req)
	for _, bad := range []string{body + "{}", body + strings.Repeat(" ", 128<<10), strings.Replace(body, "private-question", strings.Repeat("界", 2800), 1), strings.Replace(body, f.req.ConversationID, "", 1)} {
		if w := f.post(bad); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, field := range []string{`"model":"x"`, `"owner":"spoof"`, `"root":"/"`, `"read_only":false`, `"question":"duplicate"`, `"previous":[{"question":"q","answer":"a","role":"system"}]`, `"quote":"` + strings.Repeat("字", 1201) + `"`} {
		if w := f.post(strings.TrimSuffix(body, "}") + "," + field + "}"); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	r := f.local("POST", "/api/side-chat", body)
	r.Header.Del("Authorization")
	if w := serve(f.server, r); w.Code != 401 {
		t.Fatal(w.Code)
	}
	session := serve(f.server, f.local("GET", "/api/session", ""))
	r.AddCookie(session.Result().Cookies()[0])
	if w := serve(f.server, r); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := serve(f.server, f.local("GET", f.status()+"&channel=direct", "")); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := serve(f.server, f.local("POST", "/api/side-chat/cancel", sideJSON(f.req.SideChatTarget))); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.post(body); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := serve(f.server, f.local("GET", f.status(), "")); !strings.Contains(w.Body.String(), `"state":"stopped"`) {
		t.Fatal(w.Body.String())
	}
	f.req.RequestID = core.NewID("side")
	if w := f.post(sideJSON(f.req)); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	bot, err := f.db.GetEmployee(t.Context(), f.req.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	bot.ProviderID = core.ACPProviderID
	if err = f.db.UpsertEmployee(t.Context(), bot); err != nil {
		t.Fatal(err)
	}
	f.req.RequestID = core.NewID("side")
	if w := f.post(sideJSON(f.req)); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSideChatSSEAndRuntimeReadBoundary(t *testing.T) {
	reached, finish := make(chan struct{}, 1), make(chan struct{})
	f := newSideFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct{ Function struct{ Name string } }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Tools) != 1 || body.Tools[0].Function.Name != "read" {
			t.Error("unexpected tool catalog")
			http.Error(w, "bad", 400)
			return
		}
		reached <- struct{}{}
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"id":"fixture","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"public-"},"finish_reason":null}]}`)
		fmt.Fprint(w, "\n")
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
		fmt.Fprintln(w, `data: {"id":"fixture","model":"m","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":23,"completion_tokens":5,"total_tokens":28}}`)
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	})
	for path, text := range map[string]string{"a.txt": "allowed", "private/data": "internal", ".env": "credential", "binary": "x\x00y", "large": strings.Repeat("x", 32769), "block": strings.Repeat("x", 32768)} {
		if err := os.WriteFile(filepath.Join(f.root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(f.root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "src", "test.txt"), []byte("nested"), 0600); err != nil {
		t.Fatal(err)
	}
	linkErr := os.Symlink(filepath.Join(f.root, "a.txt"), filepath.Join(f.root, "link"))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.post(sideJSON(f.req)) }()
	select {
	case <-reached:
	case w := <-done:
		t.Fatal(w.Code, w.Body.String())
	case <-time.After(15 * time.Second):
		t.Fatal("provider not reached")
	}
	auth := <-f.runtime
	runtime := func(path, body string) *httptest.ResponseRecorder {
		r := f.local("POST", "/api/runtime/"+path, body)
		r.Header.Set("Authorization", auth)
		return serve(f.server, r)
	}
	for _, route := range []string{"tool", "authorize", "planning-ready", "file", "ssh-tool", "browser", "command-job", "run-log", "plugin", "mcp", "side-chat-ready", "future"} {
		if w := runtime(route, `{}`); w.Code != 403 {
			t.Fatal(route, w.Code)
		}
	}
	read := func(path string) *httptest.ResponseRecorder {
		return runtime("side-chat-read", sideJSON(map[string]string{"path": path}))
	}
	if w := read("a.txt"); w.Code != 200 || !strings.Contains(w.Body.String(), "allowed") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := read("src/test.txt"); w.Code != 200 || !strings.Contains(w.Body.String(), "nested") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, name := range []string{"../a.txt", ".env", "private/data", "binary", "large", "/a.txt", ".npmrc", "private"} {
		if w := read(name); w.Code != 403 {
			t.Fatal(name, w.Code)
		}
	}
	if linkErr == nil && read("link").Code != 403 {
		t.Fatal("link allowed")
	}
	for i := 0; i < 3; i++ {
		if w := read("block"); w.Code != 200 {
			t.Fatal(i, w.Code, w.Body.String())
		}
	}
	if read("block").Code != 403 {
		t.Fatal("cumulative read cap exceeded")
	}
	other := f.req
	other.RequestID = core.NewID("side")
	if w := f.post(sideJSON(other)); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	other.Channel, other.ConversationID = core.ChannelDirect, ""
	if w := f.post(sideJSON(other)); w.Code != 429 {
		t.Fatal(w.Code, w.Body.String())
	}
	close(finish)
	w := <-done
	stream := w.Body.String()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") || !strings.HasPrefix(stream, "event: meta\n") || strings.Count(stream, "event: done") != 1 || !strings.Contains(stream, `"answer":"public-answer"`) || !strings.Contains(stream, `"output":5`) || strings.Contains(stream, "private-question") {
		t.Fatal(w.Code, stream)
	}
	if delta := strings.Index(stream, "event: delta"); delta < 0 || delta > strings.Index(stream, "event: done") || strings.Contains(stream, "allowed") {
		t.Fatal("missing public delta or leaked file contents", stream)
	}
	status := serve(f.server, f.local("GET", f.status(), ""))
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"state":"done"`) || strings.Contains(status.Body.String(), "public-answer") || strings.Contains(status.Body.String(), "private-question") {
		t.Fatal(status.Body.String())
	}
	if read("a.txt").Code != 401 {
		t.Fatal("stale run credential accepted")
	}
}

func TestSideChatRemoteRevocationAndCancel(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		t.Run(fmt.Sprint(revoke), func(t *testing.T) {
			reached := make(chan struct{}, 1)
			f := newSideFixture(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				reached <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(12 * time.Second):
				}
			})
			config := enableRemote(t, f.remote)
			cookie, csrf := loginRemote(t, f.server, config.Token)
			request := func(method, path, body string) *http.Request {
				r := remoteRequest(method, path, body)
				r.AddCookie(cookie)
				r.Header.Set("X-Botsteam-CSRF", csrf)
				return r
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- serve(f.server, request("POST", "/api/side-chat", sideJSON(f.req))) }()
			select {
			case <-reached:
			case w := <-done:
				t.Fatal(w.Code, w.Body.String())
			case <-time.After(15 * time.Second):
				t.Fatal("stream not open")
			}
			status := serve(f.server, request("GET", f.status(), ""))
			if !strings.Contains(status.Body.String(), `"state":"running"`) {
				t.Fatal(status.Body.String())
			}
			if w := serve(f.server, f.local("GET", f.status(), "")); strings.Contains(w.Body.String(), `"state":"running"`) {
				t.Fatal("foreign receipt disclosed")
			}
			cancelPath := "/api/side-chat/cancel"
			target := sideJSON(f.req.SideChatTarget)
			if w := serve(f.server, f.local("POST", cancelPath, target)); w.Code != 409 {
				t.Fatal("foreign cancel", w.Code)
			}
			if revoke {
				if _, err := f.remote.Update(config.Revision, nil, true); err != nil {
					t.Fatal(err)
				}
			} else {
				if w := serve(f.server, request("POST", cancelPath, target)); w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			select {
			case w := <-done:
				body := w.Body.String()
				if !strings.Contains(body, `"lease_seconds":25`) || strings.Contains(body, "event: done") || !revoke && !strings.Contains(body, "event: stopped") {
					t.Fatal(body)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("stream did not stop")
			}
			for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				w := serve(f.server, f.local("GET", f.status(), ""))
				if strings.Contains(w.Body.String(), `"busy":false`) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("slot not released", w.Body.String())
				}
			}
		})
	}
}

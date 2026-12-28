package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const browserHostToken = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type browserFixture struct {
	srv    *api.Server
	db     *store.Store
	broker *permissions.Broker
	host   *browserhost.Host
	token  string
	task   *core.Task
	ui     func(string, string, io.Reader) *http.Request
}

func newBrowserFixture(t *testing.T) *browserFixture {
	t.Helper()
	srv, db, ui := setupTestServer(t)
	t.Cleanup(func() { db.Close() })
	root := evalSymlinks(t, t.TempDir())
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	if err := db.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(60*time.Millisecond, nil)
	host := browserhost.New(browserHostToken)
	srv.ConfigureServices(api.Services{Permissions: broker, Browser: host})
	task := &core.Task{ID: "browser-task", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Browser check"}
	if err := db.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	token, done := broker.Register(ctx, permissions.Run{RunID: "browser-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: task.AssignedEmployeeID, Root: root})
	t.Cleanup(func() { cancel(); done() })
	return &browserFixture{srv: srv, db: db, broker: broker, host: host, token: token, task: task, ui: ui}
}
func (f *browserFixture) request(ctx context.Context, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8099"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, req)
	return w
}
func (f *browserFixture) online() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = f.host.Poll(ctx)
}
func (f *browserFixture) grant(t *testing.T, caps ...string) {
	t.Helper()
	p, _ := f.db.GetProject(context.Background(), f.task.ProjectID)
	if err := f.broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: p.RootPath, Capabilities: caps}); err != nil {
		t.Fatal(err)
	}
}
func (f *browserFixture) context(t *testing.T, query string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("GET", "/api/browser/context?"+query, nil))
	var out map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("Browser context: %d %s", w.Code, w.Body.String())
	}
	return out
}
func TestBrowserHostAuthenticationIsSeparate(t *testing.T) {
	f := newBrowserFixture(t)
	for _, token := range []string{"", f.srv.LoginToken(), f.token, "wrong"} {
		w := f.request(context.Background(), "POST", "/api/browser-host/state", token, `{"scope":"0123456789abcdef0123456789abcdef","url":"about:blank","title":""}`)
		if w.Code != 401 {
			t.Fatalf("non-host token accepted: %d", w.Code)
		}
	}
	session := f.request(context.Background(), "POST", "/api/session", "", "")
	req := f.ui("POST", "/api/browser-host/state", strings.NewReader(`{}`))
	req.Header.Del("Authorization")
	for _, cookie := range session.Result().Cookies() {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal("UI cookie can impersonate host")
	}
	if w = f.request(context.Background(), "GET", "/api/projects", browserHostToken, ""); w.Code != 401 {
		t.Fatal("host token authorizes UI")
	}
	if w = f.request(context.Background(), "POST", "/api/runtime/browser", browserHostToken, `{"action":"snapshot"}`); w.Code != 401 {
		t.Fatal("host token authorizes runtime")
	}
	for _, kind := range []string{"origin", "remote", "host"} {
		req := f.ui("POST", "/api/browser-host/state", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+browserHostToken)
		switch kind {
		case "origin":
			req.Header.Set("Origin", "https://evil.example")
		case "remote":
			req.RemoteAddr = "192.0.2.1:1234"
		case "host":
			req.Host = "evil.example"
		}
		w := httptest.NewRecorder()
		f.srv.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("%s bypassed security: %d", kind, w.Code)
		}
	}
}
func TestBrowserOfflineDeniedExpiredAndWrongIdentitySendNothing(t *testing.T) {
	f := newBrowserFixture(t)
	body := `{"action":"navigate","url":"https://example.com"}`
	start := time.Now()
	if w := f.request(context.Background(), "POST", "/api/runtime/browser", f.token, body); w.Code != 503 {
		t.Fatalf("offline = %d %s", w.Code, w.Body.String())
	}
	if time.Since(start) > time.Second || len(f.broker.List("")) != 0 {
		t.Fatal("offline host caused approval/wait")
	}
	f.online()
	for _, body := range []string{`{"action":"snapshot","scope":"0123456789abcdef0123456789abcdef"}`, `{"action":"snapshot","project_id":"other"}`, `{"action":"click","uid":"e1"}`, `{"action":"cdp","method":"Network.getCookies"}`} {
		if w := f.request(context.Background(), "POST", "/api/runtime/browser", f.token, body); w.Code != 400 {
			t.Fatalf("forged input accepted: %d %s", w.Code, w.Body.String())
		}
	}
	if w := f.request(context.Background(), "POST", "/api/runtime/browser", f.token, `{"action":"navigate","url":"http://localhost:8099/api/session"}`); w.Code != 403 {
		t.Fatal("app origin not protected")
	}
	// A real explicit refusal and an independent approval timeout both fail closed.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.request(context.Background(), "POST", "/api/runtime/browser", f.token, body) }()
	deadline := time.Now().Add(time.Second)
	var requestID string
	for time.Now().Before(deadline) {
		for _, req := range f.broker.List("") {
			if req.Status == "pending" {
				requestID = req.ID
			}
		}
		if requestID != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if requestID == "" {
		t.Fatal("no Browser approval requested")
	}
	if err := f.broker.Resolve(requestID, false); err != nil {
		t.Fatal(err)
	}
	if w := <-done; w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.request(context.Background(), "POST", "/api/runtime/browser", f.token, body); w.Code != 403 || !strings.Contains(w.Body.String(), "expired") {
		t.Fatal("approval did not expire", w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if cmd, err := f.host.Poll(ctx); cmd != nil || err != nil {
		t.Fatal("denied/expired request reached host")
	}
	runCtx, stop := context.WithCancel(context.Background())
	defer stop()
	bad, cleanup := f.broker.Register(runCtx, permissions.Run{RunID: "wrong-run", TaskID: f.task.ID, ProjectID: f.task.ProjectID, EmployeeID: "bot_reviewer", Root: t.TempDir()})
	defer cleanup()
	if w := f.request(context.Background(), "POST", "/api/runtime/browser", bad, body); w.Code != 403 {
		t.Fatal("wrong run identity accepted", w.Code, w.Body.String())
	}
}
func TestBrowserPollResultStateAndScopeContract(t *testing.T) {
	f := newBrowserFixture(t)
	f.grant(t, "browser_control")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	poll := make(chan *httptest.ResponseRecorder, 1)
	go func() { poll <- f.request(ctx, "GET", "/api/browser-host/poll", browserHostToken, "") }()
	for !f.host.Available() && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	runtime := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		runtime <- f.request(ctx, "POST", "/api/runtime/browser", f.token, `{"action":"navigate","url":"https://example.com"}`)
	}()
	w := <-poll
	var cmd browserhost.Command
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &cmd) != nil || cmd.ID == "" || cmd.Action != "navigate" {
		t.Fatalf("poll: %d %s", w.Code, w.Body.String())
	}
	ui := f.context(t, "project_id=proj_botsteam&employee_id=bot_frontend")
	if cmd.Scope != ui["scope"] || ui["available"] != true {
		t.Fatal("UI and runtime scope diverge", cmd.Scope, ui)
	}
	result, _ := json.Marshal(map[string]any{"id": cmd.ID, "result": map[string]any{"ok": true}})
	if w = f.request(ctx, "POST", "/api/browser-host/result", browserHostToken, string(result)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = <-runtime; w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.request(ctx, "POST", "/api/browser-host/result", browserHostToken, string(result)); w.Code != 409 {
		t.Fatal("duplicate result accepted")
	}
	state, _ := json.Marshal(browserhost.State{Scope: cmd.Scope, URL: "https://example.com", Title: "Example", CanGoBack: true})
	if w = f.request(ctx, "POST", "/api/browser-host/state", browserHostToken, string(state)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	ui = f.context(t, "project_id=proj_botsteam&employee_id=bot_frontend")
	if ui["state"].(map[string]any)["title"] != "Example" {
		t.Fatal(ui)
	}
	empty, stop := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer stop()
	if w = f.request(empty, "GET", "/api/browser-host/poll", browserHostToken, ""); w.Code != 204 {
		t.Fatal("empty poll != 204", w.Code)
	}
}
func TestBrowserScopeIsolationAndDirectorylessRefusal(t *testing.T) {
	f := newBrowserFixture(t)
	ctx := context.Background()
	first := f.context(t, "project_id=proj_botsteam&employee_id=bot_frontend")["scope"]
	other := f.context(t, "project_id=proj_botsteam&employee_id=bot_reviewer")["scope"]
	if first == other {
		t.Fatal("direct employees share scope")
	}
	p, _ := f.db.GetProject(ctx, "proj_botsteam")
	p.SettingsJSON = `{"direct_session_generation":"next"}`
	if err := f.db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if f.context(t, "project_id=proj_botsteam&employee_id=bot_frontend")["scope"] == first {
		t.Fatal("session reset reused scope")
	}
	conv, err := f.db.CreateConversation(ctx, p.ID, "Browser thread")
	if err != nil {
		t.Fatal(err)
	}
	a := f.context(t, "project_id=proj_botsteam&conversation_id="+conv.ID+"&employee_id=bot_frontend")["scope"]
	b := f.context(t, "project_id=proj_botsteam&conversation_id="+conv.ID+"&employee_id=bot_reviewer")["scope"]
	if a != b || a == first {
		t.Fatal("project conversation must share within its own thread")
	}
	if err := f.db.UpsertProject(ctx, &core.Project{ID: "browser-other-project", RootPath: t.TempDir(), SettingsJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("GET", "/api/browser/context?project_id=browser-other-project&conversation_id="+conv.ID, nil))
	if w.Code != 400 {
		t.Fatal("cross-project conversation accepted")
	}
	w = httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("GET", "/api/browser/context?project_id=proj_botsteam&task_id="+f.task.ID+"&employee_id=bot_reviewer", nil))
	if w.Code != 400 {
		t.Fatal("mismatched context owner accepted")
	}
	directoryless, err := f.db.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	info := f.context(t, "project_id="+directoryless.ID+"&employee_id=bot_frontend")
	if info["available"] != false || info["scope"] == first {
		t.Fatal("directoryless context contract", info)
	}
	task := &core.Task{ID: "rootless-browser-task", ProjectID: directoryless.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "No directory"}
	if err = f.db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	token, done := f.broker.Register(runCtx, permissions.Run{RunID: "rootless", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: t.TempDir()})
	defer done()
	if w = f.request(ctx, "POST", "/api/runtime/browser", token, `{"action":"snapshot"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "directory first") {
		t.Fatal("rootless Browser bypassed directory requirement", w.Code, w.Body.String())
	}
	if len(f.broker.List("")) != 0 {
		t.Fatal("rootless Browser requested grant")
	}
}
func TestBrowserScreenshotsAndSensitiveInputsNeverEnterEvents(t *testing.T) {
	f := newBrowserFixture(t)
	f.online()
	f.grant(t, "browser_observe", "browser_control")
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 4)), nil)
	image64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	for _, body := range []string{`{"action":"screenshot"}`, `{"action":"evaluate","expression":"secret_input_expression"}`, `{"action":"fill","uid":"e1","snapshot_id":"real-snapshot","text":"secret_fill_text"}`} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- f.request(ctx, "POST", "/api/runtime/browser", f.token, body) }()
		cmd, err := f.host.Poll(ctx)
		if err != nil || cmd == nil {
			cancel()
			t.Fatal("no approved command", err)
		}
		result := map[string]any{"ok": true, "value": "private_html_payload"}
		if cmd.Action == "screenshot" {
			result = map[string]any{"image_base64": image64, "mime_type": "image/jpeg", "width": 8, "height": 4}
		}
		raw, _ := json.Marshal(result)
		if err := f.host.Complete(cmd.ID, raw, ""); err != nil {
			cancel()
			t.Fatal(err)
		}
		w := <-done
		cancel()
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if cmd.Action == "screenshot" && !strings.Contains(w.Body.String(), image64) {
			t.Fatal("screenshot not returned to Pi")
		}
	}
	events, err := f.db.ListEvents(context.Background(), f.task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(events)
	for _, secret := range []string{image64, "image_base64", "private_html_payload", "secret_fill_text", "secret_input_expression", browserHostToken} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("Browser activity leaked %q", secret)
		}
	}
}

func TestBrowserPreviewNavigationOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, result, hostError string
		status                  int
		want                    string
	}{
		{"host", "", "PRIVATE", 502, "host could not complete"},
		{"unconfirmed", `{"ok":false,"url":"PRIVATE"}`, "", 502, "navigation unconfirmed"},
		{"timeout", "", "", 504, "navigation timed out"},
		{"confirmed", `{"ok":true,"action":"navigate","title":"PRIVATE"}`, "", 200, "browser_navigated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBrowserFixture(t)
			f.srv.ConfigureServices(api.Services{Permissions: f.broker, Browser: f.host, AppBaseURL: "http://127.0.0.1:9234"})
			p, err := f.db.GetProject(t.Context(), f.task.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p.RootPath, "index.html"), []byte("ok"), 0600); err != nil {
				t.Fatal(err)
			}
			f.grant(t, "browser_control")
			f.host.Heartbeat()
			timeout := 3 * time.Second
			if tc.name == "timeout" {
				timeout = 500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				done <- f.request(ctx, "POST", "/api/runtime/tool", f.token, `{"name":"BrowserPreview","args":{"path":"index.html"}}`)
			}()
			cmd, err := f.host.Poll(ctx)
			if err != nil || cmd == nil || cmd.Action != "navigate" {
				t.Fatalf("dispatch: %+v %v", cmd, err)
			}
			if !strings.HasPrefix(cmd.URL, "http://127.0.0.1:9234/preview/") {
				t.Fatal("used runtime request host instead of desktop preview origin")
			}
			if tc.name != "timeout" {
				if err := f.host.Complete(cmd.ID, json.RawMessage(tc.result), tc.hostError); err != nil {
					t.Fatal(err)
				}
			}
			w := <-done
			body := w.Body.String()
			if w.Code != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, "PRIVATE") || strings.Contains(body, "/preview/") {
				t.Fatalf("%d %s", w.Code, body)
			}
		})
	}
}

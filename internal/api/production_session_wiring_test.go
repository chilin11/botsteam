package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

const sessionBot = "bot_frontend"

type nativeSessionFixture struct {
	srv            *Server
	root, sessions string
	mu             sync.Mutex
	requests       []string
	cwds           []string
}

func newNativeSessionFixture(t *testing.T) *nativeSessionFixture {
	t.Helper()
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		if runtime.GOOS == "windows" {
			t.Skip("set BOTSTEAM_PI_PATH to the Windows Pi executable")
		}
		pi, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	f := &nativeSessionFixture{sessions: t.TempDir()}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "unexpected fixture request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.requests = append(f.requests, string(body.Messages))
		n := len(f.requests)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		text := fmt.Sprintf("fixture-answer-%d", n)
		for _, c := range []any{map[string]any{"index": 0, "delta": map[string]string{"role": "assistant", "content": text}, "finish_reason": nil}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}} {
			b, _ := json.Marshal(map[string]any{"id": "wiring-fixture", "object": "chat.completion.chunk", "created": 1, "model": "fixture-model", "choices": []any{c}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	agent := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"local-fixture-only","models":[{"id":"fixture-model","contextWindow":32768,"maxTokens":4096}]}}}`, upstream.URL+"/v1")
	for name, contents := range map[string]string{"models.json": models, "settings.json": `{"cacheWarming":"off","compaction":{"enabled":false,"keepRecentTokens":224}}`} {
		if err := os.WriteFile(filepath.Join(agent, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.srv, _, f.root = newWiredAPIWithOptions(t, engine.Options{PiPath: pi, AgentDir: agent, SessionDir: f.sessions, PrepareRun: func(_ context.Context, _ *core.Task, p *core.Project, _ *core.Employee, _ string) (engine.RunSetup, error) {
		if p.ID == core.DirectorylessProjectID(sessionBot) {
			st, err := os.Stat(p.RootPath)
			if err != nil {
				return engine.RunSetup{}, err
			}
			entries, err := os.ReadDir(p.RootPath)
			if err != nil || !filepath.IsAbs(p.RootPath) || len(entries) != 0 || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
				return engine.RunSetup{}, fmt.Errorf("expected a private empty workdir")
			}
		}
		f.mu.Lock()
		f.cwds = append(f.cwds, p.RootPath)
		f.mu.Unlock()
		return engine.RunSetup{Env: map[string]string{"PI_OFFLINE": "1"}}, nil
	}})
	emp, err := f.srv.store.GetEmployee(t.Context(), sessionBot)
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "fixture", "fixture-model", "off", false
	if err = f.srv.store.UpsertEmployee(t.Context(), emp); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *nativeSessionFixture) submit(t *testing.T, project, conversation, channel, title, description string) *core.Task {
	t.Helper()
	w := relinkAPIRequest(f.srv, "POST", "/api/tasks", engine.SubmitTaskRequest{ProjectID: project, ConversationID: conversation, Channel: channel, Mode: core.ModeDirect, AssignedEmployeeID: sessionBot, Title: title, Description: description}, true)
	var task core.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || w.Code != 201 || task.ID == "" {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		_, jobs, _ := f.srv.engine.RuntimeActivity()
		if jobs == 0 {
			result, err := f.srv.store.GetTask(ctx, task.ID)
			if err != nil || result == nil || result.Status != core.TaskCompleted {
				t.Fatalf("task did not complete: %+v, %v", result, err)
			}
			return result
		}
		select {
		case <-ctx.Done():
			t.Fatal("native fixture task did not drain")
		case <-tick.C:
		}
	}
}

func (f *nativeSessionFixture) trace() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.requests...), append([]string{}, f.cwds...)
}

type wiringSessionHeader struct{ ID, Cwd string }

func sessionFileHeader(t *testing.T, file string) wiringSessionHeader {
	t.Helper()
	src, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	line, err := bufio.NewReaderSize(src, 64*1024).ReadSlice('\n')
	var identity wiringSessionHeader
	if err != nil || json.Unmarshal(line, &identity) != nil || identity.Cwd == "" || identity.ID == "" {
		t.Fatal("invalid session header", err)
	}
	return identity
}

func sessionFiles(t *testing.T, f *nativeSessionFixture) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(f.sessions, "*", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestProductionRelinkCompactsThenResumesExistingPiSession(t *testing.T) {
	f := newNativeSessionFixture(t)
	const project = "proj_botsteam"
	// Age two complete turns out of the small retained tail, so Pi actually asks
	// the provider for a summary instead of returning Nothing to compact.
	initial := f.submit(t, project, "", core.ChannelProject, "old-root-first-question", strings.Repeat("older history fixture. ", 210))
	latest := f.submit(t, project, initial.ConversationID, core.ChannelProject, "old-root-second-question", strings.Repeat("recent history fixture. ", 210))
	files := sessionFiles(t, f)
	if len(files) != 1 {
		t.Fatalf("expected one source session, found %d", len(files))
	}
	file := files[0]
	before := sessionFileHeader(t, file)
	if before.Cwd != f.root {
		t.Fatalf("unexpected initial cwd %q", before.Cwd)
	}
	target := canonicalWiredTempDir(t)
	w := relinkAPIRequest(f.srv, "PATCH", "/api/projects/"+project+"/path", map[string]any{"path": target, "expected_binding_revision": 0}, true)
	if w.Code != 200 {
		t.Fatalf("relink: %d %s", w.Code, w.Body.String())
	}
	if got := sessionFileHeader(t, file); got != before {
		t.Fatal("relink rewrote the private session before resume")
	}
	// This must be the first operation after the binding change, not after a new turn.
	w = relinkAPIRequest(f.srv, "POST", "/api/tasks/"+latest.ID+"/compact", map[string]string{"instructions": "retain fixture context"}, true)
	var compressed piruntime.CompactResult
	if err := json.Unmarshal(w.Body.Bytes(), &compressed); err != nil || w.Code != 200 || !strings.Contains(compressed.Summary, "fixture-answer-") {
		t.Fatalf("compact immediately after relink: %d %s", w.Code, w.Body.String())
	}
	after := sessionFileHeader(t, file)
	if after.ID != before.ID || after.Cwd != target {
		t.Fatalf("compaction did not rebind the exact session: %+v", after)
	}
	branch := f.submit(t, project, initial.ConversationID, core.ChannelProject, "continue-in-new-root", "")
	if branch.ConversationID != initial.ConversationID || len(sessionFiles(t, f)) != 1 || sessionFileHeader(t, file) != after {
		t.Fatal("resume opened a new session or moved history back")
	}
	requests, cwds := f.trace()
	if len(requests) < 4 || len(cwds) != 4 || cwds[2] != target || cwds[3] != target {
		t.Fatalf("wrong provider/use of the relinked cwd: calls=%d, cwds=%v", len(requests), cwds)
	}
	if final := requests[len(requests)-1]; !strings.Contains(final, "continue-in-new-root") || !strings.Contains(final, compressed.Summary) {
		t.Fatal("resumed provider request did not include compacted history")
	}
}

func TestProductionDirectorylessForkContinuesFromExactAnchor(t *testing.T) {
	f := newNativeSessionFixture(t)
	w := relinkAPIRequest(f.srv, "POST", "/api/direct", map[string]string{"employee_id": sessionBot}, true)
	var p core.Project
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 || !core.IsDirectorylessProject(&p) {
		t.Fatalf("create private chat: %d %s", w.Code, w.Body.String())
	}
	anchor := f.submit(t, p.ID, "", core.ChannelDirect, "before-fork-anchor", "")
	f.submit(t, p.ID, "", core.ChannelDirect, "SOURCE-POST-ANCHOR-SENTINEL", "")
	files := sessionFiles(t, f)
	if len(files) != 1 {
		t.Fatalf("source sessions = %d", len(files))
	}
	source, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.srv.store.ListEvents(t.Context(), anchor.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var end int64
	for _, event := range rows {
		if event.Type == "assistant_message_end" {
			end = event.ID
		}
	}
	if end == 0 {
		t.Fatal("no real assistant boundary")
	}
	w = relinkAPIRequest(f.srv, "POST", "/api/tasks/"+anchor.ID+"/fork", map[string]any{"assistant_end_event_id": end, "request_id": "directoryless-fork"}, true)
	var branch store.ForkResult
	if err = json.Unmarshal(w.Body.Bytes(), &branch); err != nil || w.Code != 201 || branch.ConversationID == "" || branch.ProjectID != p.ID || branch.EmployeeID != sessionBot {
		t.Fatalf("directoryless fork: %d %s", w.Code, w.Body.String())
	}
	next := f.submit(t, p.ID, branch.ConversationID, core.ChannelProject, "forked-private-next-turn", "")
	if next.ConversationID != branch.ConversationID {
		t.Fatal("branch was routed to main chat")
	}
	requests, cwds := f.trace()
	if len(requests) != 3 || len(cwds) != 3 {
		t.Fatalf("unexpected native activity: provider=%d launches=%d", len(requests), len(cwds))
	}
	got := requests[2]
	if !strings.Contains(got, "before-fork-anchor") || !strings.Contains(got, "fixture-answer-1") || !strings.Contains(got, "forked-private-next-turn") || strings.Contains(got, "SOURCE-POST-ANCHOR-SENTINEL") || strings.Contains(got, "fixture-answer-2") {
		t.Fatal("branch provider context did not end at the selected reply")
	}
	if old, err := os.ReadFile(files[0]); err != nil || string(old) != string(source) {
		t.Fatal("branch continued in the source session", err)
	}
	if len(sessionFiles(t, f)) != 2 || cwds[0] == cwds[2] || cwds[1] == cwds[2] {
		t.Fatal("branch did not isolate the session and temporary CWD")
	}
	project, err := f.srv.store.GetProject(t.Context(), p.ID)
	if err != nil || !core.IsDirectorylessProject(project) {
		t.Fatal("Fork attached a working directory to the project", err)
	}
	for _, cwd := range cwds {
		if _, err := os.Stat(cwd); !os.IsNotExist(err) {
			t.Fatal("private run workspace was not cleaned", err)
		}
	}
}

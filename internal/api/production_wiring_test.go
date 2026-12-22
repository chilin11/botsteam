package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func newWiredAPI(t *testing.T) (*Server, *permissions.Broker, string) {
	t.Helper()
	return newWiredAPIWithOptions(t, engine.Options{PiPath: "/not-used-in-wiring-fixture"})
}

func newWiredAPIWithOptions(t *testing.T, opts engine.Options) (*Server, *permissions.Broker, string) {
	t.Helper()
	data := t.TempDir()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(data, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.GetProject(t.Context(), "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = db.UpsertProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	b := permissions.New(time.Second, nil)
	if err = b.LoadPolicies(filepath.Join(data, "permissions.json"), db); err != nil {
		t.Fatal(err)
	}
	e := engine.NewEngine(db, opts)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.Close(ctx)
	})
	srv := NewServer(db, e, nil, root)
	srv.ConfigureServices(Services{Permissions: b, DataDir: data})
	return srv, b, root
}

func TestProductionCommandJobRuntimeAndRoutes(t *testing.T) {
	if !engine.LocalBashCommandJobsAvailable() {
		t.Skip("Go-managed Bash is POSIX-only")
	}
	srv, b, root := newWiredAPI(t)
	task := &core.Task{ID: "task_job_fixture", ProjectID: "proj_botsteam", Mode: core.ModeDirect, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Title: "Job fixture"}
	if err := srv.store.CreateTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	run := &core.Run{ID: "run_job_fixture", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
	if err := srv.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: task.ProjectID, Root: root, Capabilities: []string{"shell"}}); err != nil {
		t.Fatal(err)
	}
	token, cleanup := b.Register(t.Context(), permissions.Run{RunID: run.ID, TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: root})
	defer cleanup()
	post := func(token, raw string) *httptest.ResponseRecorder {
		return wiredRuntimeRequest(srv, token, "command-job", raw)
	}
	w := post(token, `{"name":"bash","call_id":"bash-1","args":{"command":"printf fixture-output","timeout":2}}`)
	var receipt engine.CommandJobResult
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || w.Code != 200 || receipt.State != "exited" || receipt.ExitCode == nil || *receipt.ExitCode != 0 || receipt.Background || !strings.Contains(receipt.Output, "fixture-output") {
		t.Fatalf("command receipt %d %s", w.Code, w.Body.String())
	}
	marker := filepath.Join(root, "detached-ran")
	if w := post(token, `{"name":"bash","call_id":"bash-detach","args":{"command":"touch `+marker+` &"}}`); w.Code != 400 || !strings.Contains(w.Body.String(), "Not run") {
		t.Fatalf("detached command must be refused with guidance: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("refused command ran: %v", err)
	}
	for _, name := range []string{"task_wait", "task_stop"} {
		w = post(token, fmt.Sprintf(`{"name":%q,"call_id":%q,"args":{"job_id":%q}}`, name, name, receipt.JobID))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"exited"`) {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		id         string
		caps       []string
		readOnly   bool
		wait, stop int
	}{
		{"no-shell", []string{"files"}, false, 403, 403},
		{"read-only", []string{"shell"}, true, 200, 403},
	} {
		id, done := b.Register(t.Context(), permissions.Run{RunID: tc.id, TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: root, ToolCapabilities: tc.caps, ReadOnly: tc.readOnly})
		defer done()
		for name, want := range map[string]int{"task_wait": tc.wait, "task_stop": tc.stop} {
			w := post(id, fmt.Sprintf(`{"name":%q,"call_id":"role-check","args":{"job_id":%q}}`, name, receipt.JobID))
			if w.Code != want {
				t.Fatalf("%s/%s = %d; want %d", tc.id, name, w.Code, want)
			}
		}
	}
	route := "/api/tasks/" + task.ID + "/command-jobs/" + receipt.JobID
	if w = relinkAPIRequest(srv, "GET", route, nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), "fixture-output") {
		t.Fatalf("workbench job route: %d %s", w.Code, w.Body.String())
	}
}

func TestProductionPiRejectsConflictingFileArgumentsBeforeExecution(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH to run the native wrapper fixture")
	}
	srv, b, root := newWiredAPI(t)
	if err := os.WriteFile(filepath.Join(root, ".npmrc"), []byte("fixture private body"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "proj_botsteam", Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	token, cleanup := b.Register(ctx, permissions.Run{RunID: "native-alias-check", TaskID: "wrapper-fixture", ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Root: root})
	defer cleanup()
	var preflight, effects atomic.Int32
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/runtime/validate-tool-arguments":
			preflight.Add(1)
		case "/api/runtime/file", "/api/runtime/authorize", "/api/runtime/ssh-tool":
			effects.Add(1)
		}
		srv.ServeHTTP(w, r)
	}))
	defer bridge.Close()
	var calls atomic.Int32
	reply := make(chan string, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		var delta map[string]any
		reason := "stop"
		if calls.Add(1) == 1 {
			reason = "tool_calls"
			delta = map[string]any{"tool_calls": []any{
				map[string]any{"index": 0, "id": "call_write", "type": "function", "function": map[string]string{"name": "write", "arguments": `{"path":"never.txt","file_path":"different.txt","content":"must not write"}`}},
				map[string]any{"index": 1, "id": "call_edit", "type": "function", "function": map[string]string{"name": "edit", "arguments": `{"path":".npmrc","edits":[{"oldText":"a","old_text":"b","newText":"c"}]}`}},
			}}
		} else {
			select {
			case reply <- string(body.Messages):
			default:
			}
			delta = map[string]any{"role": "assistant", "content": "fixture done"}
		}
		for _, d := range []struct {
			delta  map[string]any
			finish any
		}{{delta, nil}, {map[string]any{}, reason}} {
			chunk, _ := json.Marshal(map[string]any{"id": "native-fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": d.delta, "finish_reason": d.finish}}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()
	agent := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"fake-local-key","models":[{"id":"m","contextWindow":32768,"maxTokens":2048}]}}}`, provider.URL+"/v1")
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	c, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: root, AgentDir: agent, ExtensionPath: extension, ProviderID: "fixture", ModelID: "m", ThinkingLevel: "off", Env: map[string]string{"PI_OFFLINE": "1", "BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Prompt(ctx, "fixture prompt"); err != nil {
		t.Fatal(err)
	}
	if err = c.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-reply:
		if strings.Count(got, "alias_conflict") != 2 || strings.Contains(got, "fixture private body") {
			t.Fatalf("Pi did not receive the two safe argument failures: %s", got)
		}
	default:
		t.Fatal("missing follow-up model request")
	}
	if preflight.Load() != 2 || effects.Load() != 0 || len(b.List("")) != 0 {
		t.Fatalf("unexpected bridge effects preflight=%d effects=%d", preflight.Load(), effects.Load())
	}
	if _, err = os.Stat(filepath.Join(root, "never.txt")); !os.IsNotExist(err) {
		t.Fatal("conflicting write changed workspace", err)
	}
}

func TestProductionRelinkRouteFencesPublicationAndRevokes(t *testing.T) {
	srv, b, oldRoot := newWiredAPI(t)
	next, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = b.SetPolicy(permissions.Policy{ProjectID: "proj_botsteam", Root: oldRoot, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	if w := relinkAPIRequest(srv, "POST", "/api/projects", map[string]string{"root_path": next}, true); w.Code != 200 {
		t.Fatalf("open placeholder: %d %s", w.Code, w.Body.String())
	}
	body := map[string]any{"path": next, "expected_binding_revision": 0}
	const route = "/api/projects/proj_botsteam/path"
	release, ok := srv.publications.Begin()
	if !ok {
		t.Fatal("fixture publication lock")
	}
	w := relinkAPIRequest(srv, "PATCH", route, body, true)
	release()
	if w.Code != 409 || !strings.Contains(w.Body.String(), "project_busy") {
		t.Fatalf("publisher not fenced: %d %s", w.Code, w.Body.String())
	}
	if w = relinkAPIRequest(srv, "PATCH", route, body, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"binding_revision":1`) || !strings.Contains(w.Body.String(), `"absorbed_project_id"`) {
		t.Fatalf("production relink: %d %s", w.Code, w.Body.String())
	}
	if got := b.PolicyState("proj_botsteam", next); got.InheritsDefault || got.BindingRevision != 1 || len(got.Capabilities) != 0 {
		t.Fatalf("new root inherited grants: %+v", got)
	}
	if _, err := os.Stat(oldRoot); err != nil {
		t.Fatal("relink modified original path", err)
	}
}

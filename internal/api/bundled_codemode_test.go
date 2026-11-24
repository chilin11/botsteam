package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// Real bundled Pi + engine + runtime bridge: one codemode script writes and
// reads a project file. The write must go through Go (claim, CAS, durable
// change accounting) exactly like a direct call, and only one model round trip
// is spent on the two tool calls.
func TestBundledCodemodeScriptWritesThroughGo(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	dir := t.TempDir()
	root, agent, sessions := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent"), filepath.Join(dir, "sessions")
	for _, path := range []string{root, agent} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, _ = filepath.EvalSymlinks(root)
	script := `await tools.write({ path: "out.txt", content: "hello codemode\n" }); return await tools.read({ path: "out.txt" });`
	var mu sync.Mutex
	var bodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		declared := false
		for _, tool := range body.Tools {
			declared = declared || tool.Function.Name == "codemode"
		}
		mu.Lock()
		bodies = append(bodies, string(body.Messages))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if n == 1 && declared {
			args, _ := json.Marshal(map[string]string{"code": script})
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "cm-1", "type": "function", "function": map[string]any{"name": "codemode", "arguments": string(args)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": fmt.Sprintf("reply-%d declared=%v", n, declared)}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}}
	raw, _ := json.Marshal(models)
	_ = os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600)
	_ = os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	// Default (nil) capabilities include scripting.
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact, emp.ToolCapabilities = "offline", "m", "off", false, nil
	if err := db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_read", "file_write"}}); err != nil {
		t.Fatal(err)
	}
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: sessions, PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: project.RootPath, ToolCapabilities: emp.ToolCapabilities})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL

	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "write with codemode"})
	if err != nil {
		t.Fatal(err)
	}
	var latest *core.Task
	for ctx.Err() == nil {
		if latest, err = db.GetTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		if store.Terminal(latest.Status) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if latest == nil || latest.Status != core.TaskCompleted {
		t.Fatalf("task did not complete: %+v", latest)
	}
	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("model requests=%d (codemode not declared or extra round trips): %v", len(got), got)
	}
	if !strings.Contains(got[1], "Script completed") || !strings.Contains(got[1], "hello codemode") {
		t.Fatalf("script output did not reach the model: %s", got[1])
	}
	if data, err := os.ReadFile(filepath.Join(root, "out.txt")); err != nil || string(data) != "hello codemode\n" {
		t.Fatalf("nested write did not land: %q %v", data, err)
	}
	if latest.Handoff == nil || len(latest.Handoff.ChangedFiles) != 1 || latest.Handoff.ChangedFiles[0] != "out.txt" {
		t.Fatalf("nested write missing from the durable handoff changed_files: %+v", latest.Handoff)
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	nested := map[string]bool{}
	for _, ev := range events {
		if strings.Contains(ev.Payload, "invalid_tool_event") {
			t.Fatalf("tool event dropped as invalid: %s", ev.Payload)
		}
		if ev.Type == "tool_execution_end" && strings.Contains(ev.Payload, `"cm-1/`) {
			var payload struct {
				ToolName string `json:"toolName"`
			}
			_ = json.Unmarshal([]byte(ev.Payload), &payload)
			nested[payload.ToolName] = true
		}
	}
	if !nested["write"] || !nested["read"] {
		t.Fatalf("nested tool events not persisted for the activity view: %v", nested)
	}
}

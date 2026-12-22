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
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// Real bundled Pi + engine: streamed reasoning is persisted as thinking_delta
// before the visible reply, for the member trace only. It never becomes part of
// the reply, result summary or WIP.
func TestBundledPiPersistsThinkingSeparatelyFromReply(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := t.TempDir()
	root, agent := filepath.Join(dir, "workspace"), filepath.Join(dir, "private/agent")
	os.MkdirAll(root, 0o700)
	os.MkdirAll(agent, 0o700)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		emit(map[string]any{"role": "assistant", "reasoning_content": "Checking the scope. "}, nil)
		emit(map[string]any{"reasoning_content": "Plan is clear."}, nil)
		emit(map[string]any{"content": "Visible reply."}, nil)
		emit(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "reasoning": true, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(ctx, p)
	emp, _ := db.GetEmployee(ctx, "bot_frontend")
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "low", false
	db.UpsertEmployee(ctx, emp)
	broker := permissions.New(time.Second, nil)
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: filepath.Join(dir, "private/sessions"), PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "Answer briefly"})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		if latest, _ := db.GetTask(ctx, task.ID); latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task.Status != core.TaskCompleted || task.ResultSummary != "Visible reply." {
		t.Fatalf("task: %s %q", task.Status, task.ResultSummary)
	}
	events, _ := db.ListEvents(ctx, task.ID, 0, 200)
	var thinking, text strings.Builder
	order := []string{}
	for _, ev := range events {
		switch ev.Type {
		case "thinking_delta":
			thinking.WriteString(ev.Payload)
		case "text_delta":
			text.WriteString(ev.Payload)
		case "task_completed":
			if strings.Contains(ev.Payload, "Checking the scope") {
				t.Fatal("reasoning leaked into the final reply event")
			}
		default:
			continue
		}
		if len(order) == 0 || order[len(order)-1] != ev.Type {
			order = append(order, ev.Type)
		}
	}
	if thinking.String() != "Checking the scope. Plan is clear." || text.String() != "Visible reply." {
		t.Fatalf("thinking=%q text=%q", thinking.String(), text.String())
	}
	if strings.Join(order, ",") != "thinking_delta,text_delta,task_completed" {
		t.Fatalf("durable order must follow the stream: %v", order)
	}
}

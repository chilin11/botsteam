package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Two plan members run at the same time in one workspace (the fixture refuses to
// answer either until both are mid-run), and the shared file stays owned by the
// member that wrote it first while that member is still running.
func TestBundledPiParallelMembersWithFileOwnership(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	os.MkdirAll(root, 0700)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(agent, 0700)

	var frontendCalls, backendCalls, requests atomic.Int32
	var sawConflict, leaderDone, contestedWritten atomic.Bool
	var sawReadWarning, sawBatchWarning atomic.Bool
	bothStarted := make(chan struct{})
	var startOnce sync.Once
	var started sync.WaitGroup
	started.Add(2)
	go func() { started.Wait(); startOnce.Do(func() { close(bothStarted) }) }()
	frontendWrote, backendTried := make(chan struct{}), make(chan struct{})
	var wroteOnce, triedOnce sync.Once
	wait := func(ch chan struct{}) bool {
		select {
		case <-ch:
			return true
		case <-time.After(8 * time.Second):
			return false
		}
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || requests.Add(1) > 24 {
			http.Error(w, "bad fixture request", 500)
			return
		}
		var system, user, tool strings.Builder
		for _, m := range body.Messages {
			var text string
			if json.Unmarshal(m.Content, &text) != nil {
				var blocks []struct {
					Text string `json:"text"`
				}
				json.Unmarshal(m.Content, &blocks)
				for _, b := range blocks {
					text += b.Text
				}
			}
			switch m.Role {
			case "system", "developer":
				system.WriteString(text)
			case "user":
				user.WriteString(text)
			case "tool":
				tool.WriteString(text)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "offline", "object": "chat.completion.chunk", "created": 1, "model": "team-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		call := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		final := func(text string) {
			emit(map[string]any{"role": "assistant", "content": text}, nil)
			emit(map[string]any{}, "stop")
		}
		defer fmt.Fprint(w, "data: [DONE]\n\n")
		switch {
		case strings.Contains(system.String(), "Selected role: Frontend Fixture"):
			switch frontendCalls.Add(1) {
			case 1:
				started.Done()
				if !wait(bothStarted) {
					final("members did not run in parallel")
					return
				}
				// A failed edit must not keep the file it touched owned for the whole run.
				call("fe-bad-edit", "edit", map[string]any{"path": "contested.txt", "edits": []any{map[string]any{"oldText": "text-that-is-not-there", "newText": "frontend"}}})
			case 2:
				call("fe-write", "write", map[string]any{"path": "shared.txt", "content": "frontend"})
			case 3:
				call("fe-edit", "edit", map[string]any{"path": "shared.txt", "edits": []any{map[string]any{"oldText": "frontend", "newText": "frontend\nchecked\n"}}})
			case 4:
				call("fe-check", "bash", map[string]any{"command": "test -s shared.txt"})
			case 5:
				call("fe-shell", "bash", map[string]any{"command": "printf 'stdout-preview\\n'; printf 'stderr-preview\\n' >&2; exit 3"})
			case 6:
				wroteOnce.Do(func() { close(frontendWrote) })
				wait(backendTried) // stay live while the teammate attempts the same file
				final("Wrote shared.txt")
			default:
				final("Wrote shared.txt")
			}
		case strings.Contains(system.String(), "Selected role: Backend Fixture"):
			switch backendCalls.Add(1) {
			case 1:
				started.Done()
				if !wait(bothStarted) {
					final("members did not run in parallel")
					return
				}
				call("be-own", "write", map[string]any{"path": "api.txt", "content": "backend"})
			case 2:
				wait(frontendWrote) // the frontend is still live and had a failed edit of contested.txt
				call("be-contested", "write", map[string]any{"path": "contested.txt", "content": "backend"})
			case 3:
				contestedWritten.Store(!strings.Contains(tool.String(), "owned by member"))
				call("be-read", "read", map[string]any{"path": "shared.txt"})
			case 4:
				sawReadWarning.Store(strings.Contains(tool.String(), "[teammate_claim]") && strings.Contains(tool.String(), "Do not edit") && strings.Contains(tool.String(), "checked"))
				call("be-batch", "read_batch", map[string]any{"files": []any{map[string]string{"path": "shared.txt"}, map[string]string{"path": "api.txt"}}})
			case 5:
				var result struct {
					Items []struct {
						Path     string
						Conflict string `json:"write_conflict"`
					}
					Notice string `json:"write_notice"`
				}
				var text string
				last := body.Messages[len(body.Messages)-1]
				if last.Role == "tool" && json.Unmarshal(last.Content, &text) == nil && json.Unmarshal([]byte(text), &result) == nil && len(result.Items) == 2 && result.Items[0].Path == "shared.txt" && result.Items[0].Conflict == "teammate_claim" && result.Items[1].Path == "api.txt" && result.Items[1].Conflict == "" && strings.Contains(result.Notice, "Do not edit") {
					sawBatchWarning.Store(true)
				} else {
					t.Errorf("unexpected batch warning: %.600s", last.Content)
				}
				// Intentionally ignore the advisory to verify enforcement is independent.
				call("be-shared", "write", map[string]any{"path": "shared.txt", "content": "backend overwrite"})
			default:
				if strings.Contains(tool.String(), "owned by member") {
					sawConflict.Store(true)
				}
				triedOnce.Do(func() { close(backendTried) })
				final("Wrote api.txt; shared.txt is owned by the frontend, reported for the Leader")
			}
		case strings.Contains(user.String(), `"status":"completed"`):
			leaderDone.Store(true)
			final("Both members delivered in parallel.")
		default:
			call("plan", "delegate_tasks", map[string]any{"plan_id": "parallel-v1", "summary": "Parallel front and back", "tasks": []any{
				map[string]any{"key": "fe", "assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit frontend fixture for the file-claim concurrency test"}, "title": "Frontend", "description": "Own shared.txt.", "acceptance": "shared.txt written"},
				map[string]any{"key": "be", "assigned_employee_id": "bot_backend_senior", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit backend fixture for the file-claim concurrency test"}, "title": "Backend", "description": "Own api.txt.", "acceptance": "api.txt written"},
			}})
		}
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline-team": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "team-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath, p.Mode = root, core.ModeLeader
	db.UpsertProject(ctx, p)
	for id, name := range map[string]string{"bot_leader": "Leader Fixture", "bot_frontend": "Frontend Fixture", "bot_backend_senior": "Backend Fixture"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.Name, emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = name, "offline-team", "team-fixture", "off", false
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write", "shell"}}); err != nil {
		t.Fatal(err)
	}
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 3, PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	os.WriteFile(filepath.Join(root, "contested.txt"), []byte("base"), 0600)
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Build both sides at once"})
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
	if task.Status != core.TaskCompleted || !leaderDone.Load() {
		t.Fatalf("team did not finish: %s %q", task.Status, task.ResultSummary)
	}
	children, _ := db.ListSubtasks(ctx, task.ID)
	for _, child := range children {
		if child.Status != core.TaskCompleted || strings.Contains(child.ResultSummary, "did not run in parallel") {
			t.Fatalf("member was not parallel or failed: %+v", child)
		}
	}
	if !sawReadWarning.Load() || !sawBatchWarning.Load() {
		t.Fatalf("warnings not received before write: native=%t batch=%t", sawReadWarning.Load(), sawBatchWarning.Load())
	}
	shared, _ := os.ReadFile(filepath.Join(root, "shared.txt"))
	own, _ := os.ReadFile(filepath.Join(root, "api.txt"))
	if string(shared) != "frontend\nchecked\n" || string(own) != "backend" || !sawConflict.Load() {
		t.Fatalf("file ownership not enforced: shared=%q api=%q conflictSeen=%t", shared, own, sawConflict.Load())
	}
	contested, _ := os.ReadFile(filepath.Join(root, "contested.txt"))
	if string(contested) != "backend" || !contestedWritten.Load() {
		t.Fatalf("a failed edit kept the file locked for the teammate: contested=%q", contested)
	}
	observedWrite, observedEdit, observedShell, observedCommand := false, false, false, false
	for _, child := range children {
		events, err := db.ListEvents(ctx, child.ID, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type != "tool_execution_end" && event.Type != "tool_execution_start" {
				continue
			}
			var activity struct {
				ToolName string `json:"toolName"`
				CallID   string `json:"toolCallId"`
				IsError  bool   `json:"isError"`
				ExitCode *int   `json:"exitCode"`
				Summary  string `json:"summary"`
				Args     struct {
					Command string `json:"command"`
				} `json:"args"`
				Changes *struct {
					Added   int `json:"added"`
					Removed int `json:"removed"`
				} `json:"changes"`
			}
			if json.Unmarshal([]byte(event.Payload), &activity) != nil {
				t.Fatal("invalid activity JSON")
			}
			// Native end events omit args; the UI merges them from the matching start.
			if event.Type == "tool_execution_start" {
				if activity.CallID == "fe-shell" {
					observedCommand = strings.Contains(activity.Args.Command, "exit 3")
				}
				continue
			}
			if activity.CallID == "fe-shell" {
				observedShell = activity.ToolName == "bash" && activity.IsError && activity.ExitCode != nil && *activity.ExitCode == 3 && strings.Contains(activity.Summary, "stdout-preview") && strings.Contains(activity.Summary, "stderr-preview")
				// The Leader AND teammate read the persisted receipt, not the model's final reply.
				for _, caller := range []string{task.ID, children[0].ID, children[1].ID} {
					args, _ := json.Marshal(map[string]string{"task_id": child.ID})
					v, err := eng.RuntimeTool(ctx, caller, "task_result", args)
					if err != nil {
						t.Fatal(err)
					}
					raw, _ := json.Marshal(v.(map[string]any)["command_evidence"])
					var receipt struct {
						Commands []struct {
							RunID      string   `json:"run_id"`
							Exit       *int     `json:"exit_code"`
							Seconds    *float64 `json:"wall_time_seconds"`
							Transport  string
							Command    string
							WriteOrder string `json:"observed_write_order"`
						}
					}
					if json.Unmarshal(raw, &receipt) != nil || len(receipt.Commands) != 2 {
						t.Fatalf("missing command: %s", raw)
					}
					check, c := receipt.Commands[0], receipt.Commands[1]
					if check.Command != "test -s shared.txt" || check.Exit == nil || *check.Exit != 0 || check.Seconds == nil || check.WriteOrder != "write_completed_after_command" {
						t.Fatalf("missing real workspace check: %s", raw)
					}
					if c.RunID != event.RunID || c.Exit == nil || *c.Exit != 3 || c.Seconds == nil || c.Transport != "local" || c.WriteOrder != "write_completed_after_command" || strings.Contains(string(raw), "stdout-preview") {
						t.Fatalf("bad command receipt: %s", raw)
					}
				}
			}
			if activity.ToolName != "write" && activity.ToolName != "edit" {
				continue
			}
			for _, forbidden := range []string{`"content"`, `"oldText"`, `"newText"`, `"diff"`, `"patch"`} {
				if strings.Contains(event.Payload, forbidden) {
					t.Fatalf("file body/diff persisted: %s", event.Payload)
				}
			}
			if activity.CallID == "fe-write" {
				observedWrite = activity.Changes != nil && activity.Changes.Added == 1 && activity.Changes.Removed == 0 && !activity.IsError
			}
			if activity.CallID == "fe-edit" {
				observedEdit = activity.Changes != nil && activity.Changes.Added == 2 && activity.Changes.Removed == 1 && !activity.IsError
			}
			if activity.IsError && activity.Changes != nil {
				t.Fatal("failed tool advertised changes", event.Payload)
			}
		}
	}
	if !observedWrite || !observedEdit || !observedShell || !observedCommand {
		t.Fatalf("real tool metadata missing from SQLite events: write=%t edit=%t shell=%t command=%t", observedWrite, observedEdit, observedShell, observedCommand)
	}
	t.Logf("bundled Pi: %d members ran concurrently; teammate write to an owned file was rejected; a failed edit released its claim; %d localhost requests, zero paid inference", len(children), requests.Load())
}

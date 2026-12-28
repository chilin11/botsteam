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
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestBundledChecklistCompletionCheck(t *testing.T) {
	for _, mode := range []string{"closed", "corrected", "still-open", "command-warning"} {
		t.Run(mode, func(t *testing.T) {
			list := func(status string) scheduledReply {
				return scheduledReply{Tool: "todo_write", Args: map[string]any{"todos": []map[string]string{
					{"content": "Read", "status": "completed"}, {"content": "Check fixture", "status": status}, {"content": "Withdrawn", "status": "cancelled"},
				}}}
			}
			queue := make(chan func(), 1)
			f := newScheduledFixture(t, func(req scheduledModelRequest, n int) scheduledReply {
				_, user, _ := req.text()
				if mode == "command-warning" {
					switch n {
					case 1:
						return scheduledReply{Tool: "bash", Args: map[string]any{"command": "exit 7"}}
					case 2:
						return list("completed")
					}
					if !strings.Contains(string(req.Messages[len(req.Messages)-1].Content), "failed or was blocked") {
						t.Error("missing command warning in final tool result")
					}
					return scheduledReply{Text: "Command exited 7"}
				}
				switch n {
				case 1:
					if mode == "closed" {
						return list("completed")
					}
					return list("in_progress")
				case 2:
					if mode == "corrected" {
						select {
						case enqueue := <-queue:
							enqueue()
						case <-time.After(5 * time.Second):
							t.Error("missing correction")
						}
					}
					return scheduledReply{Text: "First answer"}
				case 3:
					if !strings.Contains(user, "checklist positions [2]") || strings.Contains(user, "LOOP_STATUS") {
						t.Errorf("wrong repair prompt: %s", user)
					}
					if mode == "corrected" {
						if strings.Count(user, "Only check locally") != 1 {
							t.Error("checklist continuation lost or duplicated a queued correction")
						}
						return list("completed")
					}
				}
				return scheduledReply{Text: "Final answer"}
			})
			task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "Check fixture", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "corrected" {
				id := task.ID
				queue <- func() {
					if _, err := f.db.QueueSteer(f.ctx, "steer_checklist", id, "", "Only check locally"); err != nil {
						t.Error(err)
					}
				}
			}
			for !store.Terminal(task.Status) {
				time.Sleep(20 * time.Millisecond)
				if task, err = f.db.GetTask(f.ctx, task.ID); err != nil {
					t.Fatal(err)
				}
			}
			want, calls, answer, wantPrompts := core.TaskCompleted, int32(4), "Final answer", 2
			if mode == "closed" {
				calls, answer, wantPrompts = 2, "First answer", 1
			} else if mode == "command-warning" {
				calls, answer, wantPrompts = 3, "Command exited 7", 1
			} else if mode == "still-open" {
				want, calls = core.TaskFailed, 3
				if task.Handoff == nil || !strings.Contains(task.Handoff.UnresolvedIssues, "items [2] remain open") {
					t.Fatal(task.Handoff)
				}
			}
			events, err := f.db.ListEvents(f.ctx, task.ID, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			run, prompts := "", 0
			for _, ev := range events {
				if ev.Type == "run_prompt_accepted" {
					if run != "" && run != ev.RunID {
						t.Fatal("repair started a different run")
					}
					run, prompts = ev.RunID, prompts+1
				}
			}
			if prompts != wantPrompts {
				t.Fatal("unexpected continuation count", prompts)
			}
			if task.Status != want || f.requests.Load() != calls || !strings.Contains(task.ResultSummary, answer) {
				t.Fatalf("%d calls: %+v", f.requests.Load(), task)
			}
		})
	}
}

// Real bundled Pi + control.ts: the model calls todo_write twice; Go must record
// both full-list replacements as todo_update events and return the progress text.
func TestBundledPiTodoWriteRecordsChecklist(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform binary is not available")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	var requests atomic.Int32
	var sawResult atomic.Bool
	lists := []string{
		`{"todos":[{"content":"Read spec","status":"in_progress"},{"content":"Write page","status":"pending"}]}`,
		`{"todos":[{"content":"Read spec","status":"completed"},{"content":"Write page","status":"completed"}]}`,
	}
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			b, _ := json.Marshal(map[string]any{"id": "todo-fixture", "object": "chat.completion.chunk", "created": 1, "model": "todo-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if n >= 2 {
			messages, _ := json.Marshal(body["messages"])
			if strings.Contains(string(messages), "Checklist updated: 0/2 completed; current: Read spec") {
				sawResult.Store(true)
			}
		}
		if n <= 2 {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("todo-%d", n), "type": "function", "function": map[string]any{"name": "todo_write", "arguments": lists[n-1]}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": "Done."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	os.MkdirAll(agentDir, 0700)
	models := map[string]any{"providers": map[string]any{"local-todo": map[string]any{"api": "openai-completions", "baseUrl": modelServer.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "todo-fixture", "name": "Todo fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	data, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agentDir, "models.json"), data, 0600)
	os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	eng := engine.NewEngine(s, engine.Options{PiPath: piPath, AgentDir: agentDir})
	defer eng.Close(context.Background())
	task := &core.Task{ID: "todo-bundled-task", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "Checklist", Mode: core.ModeDirect}
	if err = s.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(10*time.Second, nil)
	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: dir})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "todo-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: dir})
	defer cleanup()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agentDir, ExtensionPath: extension, ProviderID: "local-todo", ModelID: "todo-fixture", ThinkingLevel: "off", Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if d, err := client.Prompt(ctx, "Track a two-step checklist with todo_write. Offline deterministic test."); err != nil || d != "accepted" {
		t.Fatalf("prompt: %s %v", d, err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range events {
		if ev.Type == "todo_update" {
			got = append(got, ev.Payload)
		}
	}
	if len(got) != 2 || got[0] != lists[0] || got[1] != lists[1] || !sawResult.Load() || requests.Load() != 3 {
		t.Fatalf("todo events=%v sawResult=%t calls=%d", got, sawResult.Load(), requests.Load())
	}
}

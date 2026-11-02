package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A real subprocess using this test binary; no Node, provider credentials or network.
func TestPiProtocolHelper(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_PROTOCOL_HELPER") != "1" {
		return
	}
	model := map[string]any{"id": "offline-model", "provider": "offline"}
	thinking := "off"
	autoCompact := false
	if raw, err := os.ReadFile(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "settings.json")); err == nil {
		var settings struct {
			Compaction struct {
				Enabled bool `json:"enabled"`
			} `json:"compaction"`
		}
		_ = json.Unmarshal(raw, &settings)
		autoCompact = settings.Compaction.Enabled
	}
	send := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		data := any(map[string]any{})
		switch req["type"] {
		case "set_model":
			model = map[string]any{"id": req["modelId"], "provider": req["provider"]}
			data = model
		case "set_thinking_level":
			thinking, _ = req["level"].(string)
		case "get_available_thinking_levels":
			data = map[string]any{"levels": []string{"off", "high"}}
		case "get_state":
			data = map[string]any{"model": model, "thinkingLevel": thinking, "autoCompactionEnabled": autoCompact}
		case "prompt":
			data = map[string]any{"disposition": "accepted"}
		case "get_session_stats":
			data = map[string]any{"tokens": map[string]int{"input": 100, "output": 23, "cacheRead": 0, "cacheWrite": 0, "total": 123}}
		case "set_auto_compaction":
			autoCompact, _ = req["enabled"].(bool)
		}
		send(map[string]any{"id": req["id"], "type": "response", "command": req["type"], "success": true, "data": data})
		if req["type"] == "prompt" {
			if os.Getenv("BOTSTEAM_TEST_MESSAGE_BOUNDARIES") == "1" {
				send(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": "PRIVATE PROMPT"}})
				send(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": "PRIVATE PROMPT"}})
				send(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "content": []any{}, "hidden": "PRIVATE START"}})
			}
			for _, delta := range []string{"preview ", "differs ", "from ", "final"} {
				send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": delta}})
			}
			if os.Getenv("BOTSTEAM_TEST_MESSAGE_BOUNDARIES") == "1" {
				send(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "preview differs from final"}, map[string]any{"type": "thinking", "thinking": "PRIVATE HIDDEN"}}}})
			}
			if os.Getenv("BOTSTEAM_TEST_STREAM_ACTIVITY") == "1" {
				send(map[string]any{"type": "tool_execution_start", "toolName": "read", "toolCallId": "read-fixture", "args": map[string]any{"path": "fixture.txt", "offset": 2}})
				send(map[string]any{"type": "tool_execution_end", "toolName": "read", "toolCallId": "read-fixture", "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "PRIVATE FILE BODY"}}}})
			}
			finalText := os.Getenv("BOTSTEAM_TEST_FINAL_TEXT")
			if finalText == "" {
				finalText = "OFFLINE FINAL RESULT"
			}
			message := map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": finalText}}}
			if os.Getenv("BOTSTEAM_TEST_MESSAGE_BOUNDARIES") == "1" {
				send(map[string]any{"type": "message_end", "message": map[string]any{"role": "toolResult", "content": "PRIVATE TOOL BODY"}})
				send(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "content": []any{}}})
				send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": finalText}})
				send(map[string]any{"type": "message_end", "message": message})
			}
			send(map[string]any{"type": "agent_end", "messages": []any{message}})
			send(map[string]any{"type": "agent_settled"})
		}
	}
	os.Exit(0)
}

func offlineEngine(t *testing.T, prepare func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error)) (*Engine, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "pi")
	body := "#!/bin/sh\nBOTSTEAM_TEST_PROTOCOL_HELPER=1 exec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run=^TestPiProtocolHelper$ -- \"$@\"\n"
	if err = os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = dir
	if err = s.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListEmployees(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, emp := range rows {
		emp.ProviderID = "offline"
		emp.ModelID = "offline-model"
		if err := s.UpsertEmployee(context.Background(), &emp); err != nil {
			t.Fatal(err)
		}
	}
	e := NewEngine(s, Options{PiPath: script, AgentDir: filepath.Join(dir, "agent"), PrepareRun: prepare, CleanupTimeout: 3 * time.Second})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return e, s
}

func awaitTask(t *testing.T, s *store.Store, id string) *core.Task {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		task, err := s.GetTask(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if store.Terminal(task.Status) {
			return task
		}
	}
	t.Fatal("task did not settle")
	return nil
}

func TestAcceptedPromptActuallyCompletesAndRecordsOutcome(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"short", "OFFLINE FINAL RESULT"},
		{"long", "BEGIN\n" + strings.Repeat("完整结果🙂\n", 3000) + "END_FINAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BOTSTEAM_TEST_FINAL_TEXT", tc.reply)
			e, s := offlineEngine(t, nil)
			ctx := context.Background()
			task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "offline task", Mode: core.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			result := awaitTask(t, s, task.ID)
			if result.Status != core.TaskCompleted || result.ResultSummary != store.BoundText(tc.reply, 8192) {
				t.Fatalf("accepted task failed or streaming preview used as final: %+v", result)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			terminal := 0
			for _, ev := range events {
				if ev.Type == "task_completed" || ev.Type == "task_failed" || ev.Type == "task_cancelled" || ev.Type == "task_interrupted" {
					terminal++
					var output struct {
						Reply string `json:"reply"`
					}
					if err := json.Unmarshal([]byte(ev.Payload), &output); err != nil {
						t.Fatal(err)
					}
					if output.Reply != tc.reply {
						t.Fatal("terminal event lost full authoritative reply")
					}
				}
			}
			if terminal != 1 {
				t.Fatalf("expected one atomic terminal event, got %d", terminal)
			}
		})
	}
}

func TestStopFenceRejectsBothDelegationPaths(t *testing.T) {
	entered, cancelled, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e, s := offlineEngine(t, func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (RunSetup, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		<-unblock
		return RunSetup{}, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parent, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "leader", Mode: core.ModeLeader})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	done := make(chan error, 1)
	go func() { _, err := e.StopAllTasks(ctx, parent.ProjectID); done <- err }()
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, directErr := e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "late child", "", nil)
	_, runtimeErr := e.RuntimeTool(ctx, parent.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"bot_frontend","title":"late tool child"}`))
	close(unblock)
	if !errors.Is(directErr, ErrProjectStopping) || !errors.Is(runtimeErr, ErrProjectStopping) {
		t.Fatalf("delegation escaped fence: direct=%v runtime=%v", directErr, runtimeErr)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	active, err := s.ListActiveTasksByProject(ctx, parent.ProjectID)
	if err != nil || len(active) != 0 {
		t.Fatalf("stop left tasks running: %v %+v", err, active)
	}
}

func TestQueuedCancellationHasExactlyOneTerminalEvent(t *testing.T) {
	entered := make(chan struct{})
	e, s := offlineEngine(t, func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (RunSetup, error) {
		close(entered)
		<-ctx.Done()
		return RunSetup{}, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "holds workspace", Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	queued, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "queued", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.CancelTask(ctx, queued.ID); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(ctx, queued.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.Type == "task_cancelled" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("cancelled pending task has %d terminal events", count)
	}
}

func TestAssistantMessageBoundariesPersistOnlyOrdinalsInStreamOrder(t *testing.T) {
	e, s := offlineEngine(t, func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		return RunSetup{Env: map[string]string{"BOTSTEAM_TEST_MESSAGE_BOUNDARIES": "1", "BOTSTEAM_TEST_STREAM_ACTIVITY": "1"}}, nil
	})
	ctx := context.Background()
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "offline boundaries", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, s, task.ID); result.Status != core.TaskCompleted {
		t.Fatalf("task failed: %+v", result)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	var text strings.Builder
	for _, event := range events {
		if strings.Contains(event.Payload, "PRIVATE") {
			t.Fatalf("raw boundary data leaked: %s", event.Type)
		}
		switch event.Type {
		case "assistant_message_start", "assistant_message_end":
			var data map[string]int
			if err := json.Unmarshal([]byte(event.Payload), &data); err != nil || len(data) != 1 || data["index"] < 1 {
				t.Fatalf("invalid bounded metadata: %q", event.Payload)
			}
			order = append(order, fmt.Sprintf("%s:%d", event.Type, data["index"]))
			if event.Type == "assistant_message_end" {
				wantText := "preview differs from final"
				if data["index"] == 2 {
					wantText += "OFFLINE FINAL RESULT"
				}
				if text.String() != wantText {
					t.Fatalf("message end overtook text: %q", text.String())
				}
			}
		case "text_delta":
			text.WriteString(event.Payload)
		case "tool_execution_start", "tool_execution_end":
			order = append(order, event.Type)
		}
	}
	want := "assistant_message_start:1,assistant_message_end:1,tool_execution_start,tool_execution_end,assistant_message_start:2,assistant_message_end:2"
	if strings.Join(order, ",") != want {
		t.Fatalf("stream boundary ordering: %v", order)
	}
	if text.String() != "preview differs from finalOFFLINE FINAL RESULT" {
		t.Fatalf("lost or duplicated text: %q", text.String())
	}
}

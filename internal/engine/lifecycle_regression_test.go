package engine

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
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
			if mode := os.Getenv("BOTSTEAM_TEST_OVERSIZE_TERMINAL"); mode != "" {
				send(map[string]any{"type": "message_end", "message": message})
				// Several bounded tool receipts can total more than 8 MiB
				// when native Pi repeats the whole run in its terminal record.
				// The fixture has no tool authority and performs no work.
				fmt.Print(`{"type":"agent_end","messages":[{"role":"toolResult","content":"SYNTHETIC REPEATED TOOL TEXT `)
				const repeated = 8<<20 + 4096
				_, _ = os.Stdout.WriteString(strings.Repeat("x", repeated))
				if mode == "malformed" {
					fmt.Println(`"}, invalid]}`)
					os.Exit(1)
				}
				if mode == "model_failure" {
					message["stopReason"] = "error"
					message["errorMessage"] = "401 synthetic invalid credentials"
				}
				raw, _ := json.Marshal(message)
				fmt.Printf(`"},%s],"willRetry":false}`+"\n", raw)
				if mode == "no_receipt" || mode == "model_failure" {
					os.Exit(1)
				}
				if mode == "oversized_tool" {
					fmt.Print(`{"type":"tool_execution_end","toolCallId":"later","toolName":"write","result":{"content":"`)
					_, _ = os.Stdout.WriteString(strings.Repeat("x", repeated))
					fmt.Println(`"},"isError":true}`)
					os.Exit(1)
				}
				send(map[string]any{"type": "agent_settled", "aborted": mode == "aborted"})
				if mode == "exit_failed" {
					os.Exit(1)
				}
				if mode == "done" {
					send(map[string]any{"type": "agent_settled", "aborted": false})
				}
				continue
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
	script := fakePiScript(t, dir, "BOTSTEAM_TEST_PROTOCOL_HELPER", "TestPiProtocolHelper")
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = dir
	if err = s.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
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
		if ev.Type == "task_failed" || strings.Contains(ev.Payload, "pre_run_failure") {
			t.Fatal("queued cancellation was misclassified as startup failure")
		}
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

func TestPreRunFailureEvent(t *testing.T) {
	const sensitive = "PRIVATE_PATH command token"
	for _, tc := range []struct{ name, stage, reason, inject string }{
		{"project_read", "project", "read_failed", `UPDATE projects SET workspace_json='invalid' WHERE id='proj_botsteam'`},
		{"project_missing", "project", "not_found", `DELETE FROM projects WHERE id='proj_botsteam'`},
		{"member_read", "member", "read_failed", `UPDATE employees SET tool_capabilities='invalid' WHERE id='bot_frontend'`},
		{"member_missing", "member", "not_found", `DELETE FROM employees WHERE id='bot_frontend'`},
		{"member_disabled", "member", "disabled", ""},
		{"model_missing", "model", "not_configured", ""},
		{"model_resolve", "model", "resolve_failed", `INSERT OR REPLACE INTO task_model_snapshots(task_id,selection_json) VALUES('fixture','invalid')`},
		{"workspace_prepare", "workspace", "prepare_failed", ""},
		{"workspace_offline", "workspace", "ssh_offline", ""},
		{"workspace_target", "workspace", "target_check_failed", `UPDATE task_workspaces SET workspace_json=replace(workspace_json,'fixture-root','different-root') WHERE task_id='fixture'`},
		{"unknown", "unknown", "unknown", `CREATE TRIGGER reject_run BEFORE INSERT ON runs BEGIN SELECT RAISE(ABORT,'model not configured: ` + sensitive + `'); END`},
		{"after_yield", "", "", `CREATE TRIGGER reject_next_run BEFORE INSERT ON runs BEGIN SELECT RAISE(ABORT,'next attempt failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, s := offlineEngine(t, nil)
			ctx := context.Background()
			p, err := s.GetProject(ctx, "proj_botsteam")
			if err != nil {
				t.Fatal(err)
			}
			// Only this subtest's temporary SQLite fixture is ever opened here.
			db, err := sql.Open("sqlite3", filepath.Join(p.RootPath, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if tc.name == "workspace_offline" || tc.name == "workspace_target" {
				p.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture-host", CanonicalRoot: "/workspace", RootIdentity: "fixture-root", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
				p.ID, p.RootPath = "fixture-ssh", ""
				if err := s.UpsertProject(ctx, p); err != nil {
					t.Fatal(err)
				}
				e.opts.RemoteWorkspace = func(context.Context, *core.WorkspaceRef) (remotessh.WorkspaceIO, error) {
					return nil, fmt.Errorf("%w: %s", remotessh.ErrOffline, sensitive)
				}
			}
			task := &core.Task{ID: "fixture", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Title: "user says model not configured", Mode: core.ModeDirect}
			if err := s.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			emp, err := s.GetEmployee(ctx, task.AssignedEmployeeID)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "model_missing":
				emp.ModelID = ""
			case "member_disabled":
				emp.Disabled = true
			case "workspace_prepare":
				p.RootPath = filepath.Join(p.RootPath, sensitive)
				if err := s.UpsertProject(ctx, p); err != nil {
					t.Fatal(err)
				}
				for _, env := range []string{"TMPDIR", "TMP", "TEMP"} {
					t.Setenv(env, p.RootPath)
				}
			case "after_yield":
				if err := s.CreateRun(ctx, &core.Run{ID: "prior", TaskID: task.ID, EmployeeID: emp.ID, Status: core.RunStarting}); err != nil {
					t.Fatal(err)
				}
				if err := s.FinishRun(ctx, "prior", core.RunAborted, 130, "leader yielded"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.inject != "" {
				if _, err := db.Exec(tc.inject); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.execute(&job{ctx: ctx, taskID: task.ID, projectID: p.ID, admitted: emp}); err == nil {
				t.Fatal("did not hit the injected failure")
			}
			// A retry of terminal persistence must not add another event or handoff revision.
			if err := s.FinalizeStartupFailure(ctx, task.ID, "", "duplicate", nil, store.PreRunUnknown); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetTask(ctx, task.ID)
			if err != nil || got.Status != core.TaskFailed || got.Handoff == nil || got.Handoff.Revision != 1 || got.Handoff.Summary != got.ResultSummary || strings.Contains(got.ResultSummary, sensitive) {
				t.Fatalf("terminal task: %+v %v", got, err)
			}
			if tc.name == "workspace_offline" && !strings.HasPrefix(got.ResultSummary, RemoteOfflineSummaryPrefix) {
				t.Fatal("lost reconnect action")
			}
			run, err := s.GetLatestRunByTask(ctx, task.ID)
			if err != nil || (run != nil) != (tc.name == "after_yield") {
				t.Fatalf("unexpected run: %+v %v", run, err)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			failed := 0
			for _, ev := range events {
				if strings.Contains(ev.Payload, sensitive) {
					t.Fatal("sensitive error in event")
				}
				if ev.Type != "task_failed" {
					continue
				}
				failed++
				var out struct {
					Cause map[string]string `json:"pre_run_failure"`
				}
				if err := json.Unmarshal([]byte(ev.Payload), &out); err != nil {
					t.Fatal(err)
				}
				if ev.RunID != "" || out.Cause["stage"] != tc.stage || out.Cause["reason"] != tc.reason || (tc.stage != "" && len(out.Cause) != 2) || (tc.stage == "" && out.Cause != nil) {
					t.Fatalf("unexpected terminal metadata: %s", ev.Payload)
				}
			}
			if failed != 1 {
				t.Fatalf("want one task_failed, got %d", failed)
			}
		})
	}
}

func TestOversizePiTerminalNeedsGenuineSettleAndCleanExecution(t *testing.T) {
	for _, tc := range []struct {
		mode, failure, failedText string
		status                    core.TaskStatus
		wantCaptured              bool
	}{
		{"done", "", "", core.TaskCompleted, false},
		{"no_receipt", "stdout_record_too_large", "did not confirm completion", core.TaskInterrupted, true},
		{"malformed", "invalid_stdout_record", "invalid Pi JSONL record", core.TaskFailed, false},
		{"oversized_tool", "stdout_record_too_large", "record exceeds 8 MiB", core.TaskFailed, false},
		{"model_failure", "authentication", "Pi assistant stopped", core.TaskFailed, false},
		{"aborted", "", "assistant stopped: aborted", core.TaskFailed, false},
		{"exit_failed", "process_exit", "subprocess exited unexpectedly", core.TaskFailed, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			const text = "SYNTHETIC COMPLETE ASSISTANT ✓"
			t.Setenv("BOTSTEAM_TEST_OVERSIZE_TERMINAL", tc.mode)
			t.Setenv("BOTSTEAM_TEST_FINAL_TEXT", text)
			// Close drains only jobs still active at shutdown. Retain this job so its
			// actual error is checked even if it exits before the terminal read.
			started := make(chan *job, 1)
			var e *Engine
			e, s := offlineEngine(t, func(_ context.Context, task *core.Task, _ *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
				e.mu.Lock()
				j := e.jobs[task.ID]
				e.mu.Unlock()
				started <- j
				return RunSetup{}, nil
			})
			ctx := context.Background()
			task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "synthetic large Pi outcome", Mode: core.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			settled := awaitTask(t, s, task.ID)
			wait, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			select {
			case j := <-started:
				runErr := e.drain(wait, []*job{j})
				if tc.failedText == "" && runErr != nil || tc.failedText != "" && (runErr == nil || !strings.Contains(runErr.Error(), tc.failedText)) {
					t.Fatalf("expected run %q, got %v", tc.failedText, runErr)
				}
			case <-wait.Done():
				t.Fatal("missing job handle")
			}
			if settled.Status != tc.status {
				t.Fatalf("status %s want %s, summary %q", settled.Status, tc.status, settled.ResultSummary)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			terminal := 0
			for _, ev := range events {
				if strings.Contains(ev.Payload, "REPEATED TOOL TEXT") {
					t.Fatal("duplicated transcript leaked into durable payload")
				}
				if ev.Type != "task_completed" && ev.Type != "task_failed" && ev.Type != "task_cancelled" && ev.Type != "task_interrupted" {
					continue
				}
				terminal++
				var out struct {
					Reply    string          `json:"reply"`
					Outcome  string          `json:"outcome"`
					Captured string          `json:"captured_reply"`
					Failure  *core.PiFailure `json:"pi_failure"`
				}
				if err := json.Unmarshal([]byte(ev.Payload), &out); err != nil {
					t.Fatal(err)
				}
				if tc.status == core.TaskCompleted {
					if out.Reply != text {
						t.Fatal("clean settle lost the exact assistant reply")
					}
				} else if out.Reply != "" {
					t.Fatal("unconfirmed or failed run became a final reply")
				}
				if tc.wantCaptured {
					if out.Outcome != "completion_unconfirmed" || out.Captured != text || out.Failure == nil || out.Failure.Status != 1 {
						t.Fatalf("unconfirmed reply incomplete: %+v", out)
					}
					info, err := e.taskResult(ctx, settled, json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, task.ID)))
					if err != nil {
						t.Fatal(err)
					}
					data := info.(map[string]any)
					if data["reply_available"] != false || data["partial_output_source"] != "captured_message_end_unconfirmed" || data["partial_output"] != text {
						t.Fatalf("chat-scoped captured reply unavailable or trusted incorrectly: %v", data)
					}
					outside := *settled
					outside.ConversationID = "different-fixture-conversation"
					info, err = e.taskResult(ctx, &outside, json.RawMessage(fmt.Sprintf(`{"task_id":%q}`, task.ID)))
					if err != nil {
						t.Fatal(err)
					}
					hidden := info.(map[string]any)
					if hidden["partial_output"] != nil || hidden["reply_available"] != false || hidden["reply_unavailable_reason"] != "outside_conversation" {
						t.Fatalf("captured reply escaped its conversation: %v", hidden)
					}
				} else if out.Captured != "" || out.Outcome != "" {
					t.Fatal("unrelated failure represented as a recoverable terminal-size outcome")
				}
				if tc.failure != "" && (out.Failure == nil || out.Failure.Code != tc.failure) {
					t.Fatalf("unexpected diagnosis: %+v, want %s", out.Failure, tc.failure)
				}
			}
			if terminal != 1 {
				t.Fatalf("expected one terminal event; got %d", terminal)
			}
			capture, err := s.GetTaskUnconfirmedReply(ctx, task.ID)
			if err != nil || (capture != nil) != tc.wantCaptured {
				t.Fatalf("captured lookup: has=%v err=%v", capture != nil, err)
			}
			reply, err := s.GetTaskFinalReply(ctx, task.ID)
			if err != nil || (reply != nil) != (tc.status == core.TaskCompleted) {
				t.Fatalf("verified lookup: has=%v err=%v", reply != nil, err)
			}
		})
	}
}

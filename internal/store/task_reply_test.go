package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestFinalReplyPersistsAtomicallyAndHonorsInterruption(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		status               core.TaskStatus
		runStatus            core.RunStatus
		interrupt, wantReply bool
	}{
		{"completed", core.TaskCompleted, core.RunSettled, false, true},
		{"capability_report", core.TaskFailed, core.RunSettled, false, true},
		{"execution_failed", core.TaskFailed, core.RunFailed, false, false},
		{"interrupted", core.TaskCompleted, core.RunSettled, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "reply.db")
			s, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			task := &core.Task{ID: "reply", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Reply"}
			if err := s.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			if tc.interrupt {
				if _, err := s.InterruptControl(ctx, task.ID, "", "User stopped"); err != nil {
					t.Fatal(err)
				}
			}
			reply := "BEGIN\n" + strings.Repeat("完整原文🙂\n", 5000) + "END_FINAL"
			summary := store.BoundText(reply, 8192)
			if err := s.FinalizeTaskWithReply(ctx, task.ID, "", tc.status, tc.runStatus, summary, "", nil, reply); err != nil {
				t.Fatal(err)
			}
			if err := s.FinalizeTaskWithReply(ctx, task.ID, "", tc.status, tc.runStatus, "must not overwrite", "", nil, "wrong reply"); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			stored, err := s.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.interrupt && stored.Status != core.TaskCancelled {
				t.Fatal("success erased user interruption")
			}
			if len(stored.ResultSummary) > 8192 || stored.ResultSummary == "must not overwrite" {
				t.Fatal("bounded summary/idempotence changed")
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, event := range events {
				if !strings.HasPrefix(event.Type, "task_") || event.Type == "task_created" || event.Type == "task_interrupt_requested" {
					continue
				}
				count++
				var output map[string]json.RawMessage
				if err := json.Unmarshal([]byte(event.Payload), &output); err != nil {
					t.Fatal(err)
				}
				raw, present := output["reply"]
				if present != tc.wantReply {
					t.Fatalf("complete reply present=%v want %v", present, tc.wantReply)
				}
				if present {
					var text string
					if err := json.Unmarshal(raw, &text); err != nil {
						t.Fatal(err)
					}
					if text != reply {
						t.Fatal("full reply lost on restart")
					}
				}
			}
			if count != 1 {
				t.Fatalf("terminal event count=%d", count)
			}
		})
	}
}

func TestFinalReplyRollsBackWithInvalidHandoff(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := &core.Task{ID: "rollback", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Rollback"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	invalid := &core.HandoffContract{Summary: strings.Repeat("x", 8193)}
	if err := s.FinalizeTaskWithReply(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "bounded", "", invalid, "full reply"); err == nil {
		t.Fatal("invalid handoff accepted")
	}
	stored, _ := s.GetTask(ctx, task.ID)
	if stored.Status != core.TaskPending || stored.ResultSummary != "" {
		t.Fatal("terminal update escaped transaction rollback")
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Type == "task_completed" || strings.Contains(event.Payload, "full reply") {
			t.Fatal("reply escaped transaction rollback")
		}
	}
}

func TestStartupFailureRollsBackIfTerminalEventCannotCommit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "startup.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := &core.Task{ID: "startup", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "test"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER reject_terminal BEFORE INSERT ON events WHEN NEW.type='task_failed' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	h := &core.HandoffContract{Summary: "fixture", SourceEmployeeID: task.AssignedEmployeeID}
	if err := s.FinalizeStartupFailure(ctx, task.ID, "", h.Summary, h, store.PreRunWorkspacePrepare); err == nil {
		t.Fatal("terminal event unexpectedly committed")
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil || got.Status != core.TaskPending || got.ResultSummary != "" || got.Handoff != nil {
		t.Fatalf("partial terminal state: %+v %v", got, err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil || len(events) != 0 {
		t.Fatalf("partial events: %+v %v", events, err)
	}
}

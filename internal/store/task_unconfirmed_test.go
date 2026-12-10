package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestUnconfirmedCapturedReplyNeverOverwritesUserStopOrCompletesDependency(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		ctx := context.Background()
		s, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		task := &core.Task{ID: "captured", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeDirect, Title: "Synthetic"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		run := &core.Run{ID: "synthetic", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
		if err := s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if cancelled {
			if _, err := s.InterruptControl(ctx, task.ID, "", "User stopped"); err != nil {
				t.Fatal(err)
			}
		}
		failure := &core.PiFailure{Source: "transport", Code: "stdout_record_too_large", Detail: "settle_receipt_missing", Status: 1}
		const captured = "Synthetic exact answer"
		if err := s.FinalizeTaskWithUnconfirmedReply(ctx, task.ID, run.ID, "unconfirmed", "missing receipt", nil, captured, failure); err != nil {
			t.Fatal(err)
		}
		if err := s.FinalizeTaskWithReply(ctx, task.ID, run.ID, core.TaskCompleted, core.RunSettled, "different result", "", nil, "must never replace"); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetTask(ctx, task.ID)
		if err != nil || (cancelled && got.Status != core.TaskCancelled) || (!cancelled && got.Status != core.TaskInterrupted) {
			t.Fatalf("terminal arbitration: %+v %v", got, err)
		}
		known, err := s.GetTaskFinalReply(ctx, task.ID)
		if err != nil || known != nil {
			t.Fatalf("unverified answer escaped into final reply: %+v %v", known, err)
		}
		data, err := s.GetTaskUnconfirmedReply(ctx, task.ID)
		if err != nil || (cancelled && data != nil) || (!cancelled && (data == nil || data.Text != captured || data.RunID != run.ID)) {
			t.Fatalf("captured answer: %+v %v", data, err)
		}
		stored, err := s.GetLatestRunByTask(ctx, task.ID)
		if err != nil || (cancelled && stored.Status != core.RunAborted) || (!cancelled && (stored.Status != core.RunFailed || stored.ExitCode != 1)) {
			t.Fatalf("run outcome: %+v %v", stored, err)
		}
		_ = s.Close()
	}
}

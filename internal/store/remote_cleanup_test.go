package store

import (
	"context"
	"testing"

	"botsteam/internal/core"
)

func TestFinalizeCancelledTaskClosesOnlyItsUnfinishedRun(t *testing.T) {
	s, _ := historyFixture(t)
	historySQL(t, s, `UPDATE tasks SET status='cancelled',result_summary='User stopped' WHERE id='root'`)
	historySQL(t, s, `UPDATE runs SET finished_at=NULL,status='starting' WHERE id='run'`)
	if err := s.FinalizeTask(context.Background(), "root", "run", core.TaskInterrupted, core.RunAborted, "Cleanup confirmed", "remote disconnected", nil); err != nil {
		t.Fatal(err)
	}
	var status, summary string
	if err := s.db.QueryRow(`SELECT status,result_summary FROM tasks WHERE id='root'`).Scan(&status, &summary); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || summary != "User stopped" {
		t.Fatalf("user decision changed: %s %s", status, summary)
	}
	historyCount(t, s, `SELECT count(*) FROM runs WHERE id='run' AND status='aborted' AND finished_at IS NOT NULL`, 1)
	if err := s.FinalizeTask(context.Background(), "root", "run", core.TaskCompleted, core.RunSettled, "Wrong success", "", nil); err != nil {
		t.Fatal(err)
	}
	historyCount(t, s, `SELECT count(*) FROM runs WHERE id='run' AND status='aborted'`, 1)
}

func TestTaskCleanupPhaseProjectsUnknownAndWaitingAncestorsWithoutMutation(t *testing.T) {
	s, _ := historyFixture(t)
	historySQL(t, s, `UPDATE tasks SET status='running' WHERE id='root'`)
	historySQL(t, s, `UPDATE remote_executions SET state='unknown'`)
	check := func(id, want string) {
		t.Helper()
		got, err := s.TaskCleanupPhase(context.Background(), id)
		if err != nil || got != want {
			t.Fatalf("%s: phase=%s want=%s err=%v", id, got, want, err)
		}
	}
	check("root", "cleanup_unknown")
	check("keep", "")
	historySQL(t, s, `UPDATE remote_executions SET task_id='legacy-child'`)
	check("legacy-child", "cleanup_unknown")
	check("root", "waiting_cleanup")
	check("other-task", "")
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id='root' AND status='running'`, 1)
	historyCount(t, s, `SELECT count(*) FROM remote_executions WHERE state='unknown'`, 1)
	historySQL(t, s, `UPDATE remote_executions SET state='cleaned'`)
	check("root", "")
}

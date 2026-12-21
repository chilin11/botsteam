package store

import (
	"botsteam/internal/core"
	"testing"
	"time"
)

func TestWorkspaceAtomicRestoreReconcile(t *testing.T) {
	ctx := t.Context()
	s, b, _ := executionFixture(t)
	execOK(t, s.SelectExecution(ctx, b.ProjectID, b.ConversationID, core.ExecutionRef{BindingID: b.ID, Generation: b.Generation, ProjectBindingRevision: b.ProjectBindingRevision}))
	task := &core.Task{ID: "root", Title: "test", ProjectID: b.ProjectID, ConversationID: b.ConversationID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	execOK(t, s.CreateTask(ctx, task))
	execOK(t, s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
	lease, err := s.AcquireExecutionLease(ctx, b, "owner", "restore", time.Minute)
	execOK(t, err)
	execOK(t, s.TransitionExecutionBinding(ctx, lease, core.BindingQuarantined, "unknown"))
	q, err := s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	o := RestoreOperation{ID: "restore", TaskID: task.ID, ProjectID: b.ProjectID, Identity: b.WorktreeIdentity, Manifest: "{}"}
	_, err = s.db.ExecContext(ctx, `INSERT INTO restore_operations(id,project_id,task_id,identity,manifest,state,expires) VALUES(?,?,?,?,?,'needs_reconciliation',0)`, o.ID, o.ProjectID, o.TaskID, o.Identity, o.Manifest)
	execOK(t, err)
	report := []RestoreComparison{{Path: "file", Status: "applied"}}
	execOK(t, s.ReconcileRestore(ctx, o, "report", report, false))
	_, err = s.db.ExecContext(ctx, `CREATE TRIGGER reject_unlock BEFORE UPDATE ON execution_bindings WHEN NEW.state='retained' BEGIN SELECT RAISE(ABORT,'crash'); END`)
	execOK(t, err)
	if err = s.ReconcileBoundRestore(ctx, o, "report", report, true, &q, b.BaseCommit); err == nil {
		t.Fatal("expected rollback")
	}
	pending, err := s.PendingRestore(ctx, o.ProjectID)
	execOK(t, err)
	if pending != o.ID {
		t.Fatal("lost pending receipt")
	}
	_, err = s.db.ExecContext(ctx, `DROP TRIGGER reject_unlock`)
	execOK(t, err)
	execOK(t, s.ReconcileBoundRestore(ctx, o, "report", report, true, &q, b.BaseCommit))
	current, err := s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	if current.State != core.BindingRetained || current.LeaseOwner != "" {
		t.Fatal(current)
	}
	var n int
	execOK(t, s.db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE type='restore_reconciled'`).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}

func TestWorkspaceBlankConversationReuse(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET title='',title_source='default' WHERE id=?`, b.ConversationID)
	execOK(t, err)
	blank, err := s.CreateConversation(ctx, b.ProjectID, "")
	execOK(t, err)
	if blank.ID == b.ConversationID {
		t.Fatal("adopted active checkout")
	}
	same, err := s.CreateConversation(ctx, b.ProjectID, "")
	execOK(t, err)
	if same.ID != blank.ID {
		t.Fatal("shared blank not reused")
	}
	execOK(t, s.SelectExecution(ctx, b.ProjectID, blank.ID, core.ExecutionRef{}))
	next, err := s.CreateConversation(ctx, b.ProjectID, "")
	execOK(t, err)
	if next.ID == blank.ID || next.ID == b.ConversationID {
		t.Fatal("adopted explicit selection")
	}
}

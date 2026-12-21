package store

import (
	"botsteam/internal/core"
	"errors"
	"testing"
)

func TestExecutionImplicitFreezeAndRetryFence(t *testing.T) {
	ctx := t.Context()
	s, b, _ := executionFixture(t)
	_, err := s.db.ExecContext(ctx, `UPDATE employees SET provider_id='offline',model_id='pi' WHERE id IN ('bot_leader','bot_frontend','bot_reviewer')`)
	execOK(t, err)
	execOK(t, s.SelectExecution(ctx, b.ProjectID, b.ConversationID, core.ExecutionRef{BindingID: b.ID, Generation: 1, ProjectBindingRevision: b.ProjectBindingRevision}))
	x, err := s.ConversationExecution(ctx, b.ProjectID, b.ConversationID)
	execOK(t, err)
	root := &core.Task{ID: "implicit", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, ProjectID: b.ProjectID, ConversationID: b.ConversationID, Title: "implicit"}
	bad := WithExecutionAdmission(ctx, &ExecutionExpectation{Mode: "managed_worktree", BindingID: b.ID, Generation: 1, SelectionRevision: 0}, false)
	if err = s.CreateTask(bad, root); !errors.Is(err, ErrExecutionSelection) {
		t.Fatal(err)
	}
	if _, err = s.UpdateConversationModel(ctx, b.ConversationID, b.ProjectID, root.AssignedEmployeeID, 0, &core.ModelSelection{ProviderID: core.ACPProviderID, ModelID: "model", ThinkingLevel: "off"}); !errors.Is(err, ErrIsolationACP) {
		t.Fatal(err)
	}
	execOK(t, s.CreateTask(ctx, root))
	ref, err := s.TaskExecution(ctx, root.ID)
	execOK(t, err)
	if ref != x.Ref {
		t.Fatal(ref)
	}
	child := func(id, emp string) *core.Task {
		return &core.Task{ID: id, ParentID: root.ID, ProjectID: b.ProjectID, AssignedEmployeeID: emp, Title: id, Mode: core.ModeDirect}
	}
	children := []*core.Task{child("one", "bot_frontend"), child("two", "bot_reviewer")}
	_, err = s.db.ExecContext(ctx, `UPDATE employees SET fallback_provider_id=?,fallback_model_id='other' WHERE id='bot_reviewer'`, core.ACPProviderID)
	execOK(t, err)
	if err = s.CreateDispatchTasks(ctx, children, `{"plan_id":"plan"}`); !errors.Is(err, ErrIsolationACP) {
		t.Fatal(err)
	}
	if rows, err := s.ListSubtasks(ctx, root.ID); err != nil || len(rows) != 0 {
		t.Fatal("partial plan", rows, err)
	}
	execOK(t, s.CreateTask(ctx, children[0]))
	inherited, err := s.TaskExecution(ctx, "one")
	execOK(t, err)
	if inherited != x.Ref {
		t.Fatal(inherited)
	}
	for _, id := range []string{"one", root.ID} {
		execOK(t, s.UpdateTaskStatus(ctx, id, core.TaskCompleted))
	}
	execOK(t, s.SelectExecution(ctx, b.ProjectID, b.ConversationID, core.ExecutionRef{SelectionRevision: x.Ref.SelectionRevision}))
	next := *root
	next.ID = "retry"
	if err = s.RetryTask(ctx, root.ID, 0, &next); !errors.Is(err, ErrExecutionTask) {
		t.Fatal("old task retry", err)
	}
	if task, _ := s.GetTask(ctx, next.ID); task != nil {
		t.Fatal("stale task persisted")
	}
}

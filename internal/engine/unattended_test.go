package engine

import (
	"context"
	"testing"

	"botsteam/internal/core"
)

func TestUnattendedTaskCoversLoopRunsAndTheirMembersOnly(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	chat := &core.Task{ID: "chat", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Chat"}
	member := &core.Task{ID: "chat-member", ProjectID: "proj_botsteam", ParentID: chat.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Step"}
	for _, task := range []*core.Task{chat, member} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []*core.Task{chat, member} {
		if e.UnattendedTask(ctx, task) {
			t.Fatalf("attended chat task %s treated as unattended", task.ID)
		}
	}
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "tick", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	iteration := &core.Task{ID: core.NewID("task")}
	if err = s.StartLoopIteration(ctx, job, iteration, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetTask(ctx, iteration.ID)
	if err != nil {
		t.Fatal(err)
	}
	loopMember := &core.Task{ID: "loop-member", ProjectID: "proj_botsteam", ParentID: stored.ID, ConversationID: stored.ConversationID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Loop step"}
	if err = s.CreateTask(ctx, loopMember); err != nil {
		t.Fatal(err)
	}
	for _, task := range []*core.Task{stored, loopMember} {
		if !e.UnattendedTask(ctx, task) {
			t.Fatalf("Loop-owned task %s not treated as unattended", task.ID)
		}
	}
}

func TestAutoApproveTaskCoversLoopAndPersistWithMembers(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	add := func(task core.Task) *core.Task {
		t.Helper()
		task.ProjectID, task.AssignedEmployeeID, task.Mode, task.Title = "proj_botsteam", "bot_frontend", core.ModeDirect, task.ID
		if err := s.CreateTask(ctx, &task); err != nil {
			t.Fatal(err)
		}
		return &task
	}
	chat := add(core.Task{ID: "chat"})
	persist := add(core.Task{ID: "persist", Persist: true})
	stored, err := s.GetTask(ctx, persist.ID)
	if err != nil || !stored.Persist {
		t.Fatal(stored, err)
	}
	for task, want := range map[*core.Task]bool{
		chat: false, add(core.Task{ID: "chat-member", ParentID: chat.ID}): false,
		stored: true, add(core.Task{ID: "persist-member", ParentID: persist.ID}): true,
		{ID: "orphan", ParentID: "missing"}: false, nil: false,
	} {
		if e.AutoApproveTask(ctx, task) != want {
			t.Errorf("task %+v: want %v", task, want)
		}
	}
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "tick", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	iteration := &core.Task{ID: core.NewID("task")}
	if err = s.StartLoopIteration(ctx, job, iteration, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	if iteration, err = s.GetTask(ctx, iteration.ID); err != nil || !e.AutoApproveTask(ctx, iteration) || !e.AutoApproveTask(ctx, add(core.Task{ID: "loop-member", ParentID: iteration.ID})) {
		t.Fatal("Loop work must be automatic:", err)
	}
}

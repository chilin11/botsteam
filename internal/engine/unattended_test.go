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

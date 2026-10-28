package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestIndependentInterruptFencesRedispatchAndExplicitRetry(t *testing.T) {
	e, s, parent, parentJob := planFixture(t)
	ctx := context.Background()
	receipt, err := e.DelegatePlan(ctx, parent.ID, samplePlan())
	if err != nil {
		t.Fatal(err)
	}
	pageID := receipt.Tasks[0].TaskID
	reviewID := receipt.Tasks[1].TaskID
	// This task is waiting for the held workspace lease, so cancellation must not start Pi.
	stopped, err := e.InterruptTask(ctx, pageID, InterruptRequest{})
	if err != nil || stopped.Status != core.TaskCancelled {
		t.Fatal(stopped, err)
	}
	if parentJob.ctx.Err() != nil {
		t.Fatal("child interrupt cancelled Leader")
	}
	c, _ := s.TaskControl(ctx, parent.ID)
	if !c.DispatchPaused {
		t.Fatal("Leader redispatch not fenced")
	}
	project, _ := s.GetProject(ctx, parent.ProjectID)
	leader, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	parent.Control = &core.TaskControl{TaskID: parent.ID} // stale startup snapshot
	prompt, _, _, err := e.assemble(ctx, parent, project, leader, project.RootPath)
	if err != nil || !strings.Contains(prompt.context, `"dispatch_paused":true`) {
		t.Fatal("resumed Leader received stale interruption control", err)
	}
	if _, err = e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "Repeat", "Must not run", nil); err == nil {
		t.Fatal("single redispatch bypassed user fence")
	}
	plan := samplePlan()
	plan.ID = "repeat"
	if _, err = e.DelegatePlan(ctx, parent.ID, plan); err == nil {
		t.Fatal("batch redispatch bypassed user fence")
	}
	child, _ := s.GetTask(ctx, reviewID)
	if err = e.waitDependencies(ctx, child); !errors.Is(err, errDependencyInterrupted) {
		t.Fatal("dependency was not blocked", err)
	}
	if run, _ := s.GetLatestRunByTask(ctx, reviewID); run != nil {
		t.Fatal("blocked dependency started Pi")
	}
	retry, err := e.RetryTask(ctx, pageID, RetryRequest{Revision: stopped.Control.Revision, EmployeeID: "bot_reviewer", Instructions: "Inspect current file before continuing"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.RetryTask(ctx, pageID, RetryRequest{Revision: stopped.Control.Revision})
	if err != nil || again.ID != retry.ID {
		t.Fatal("duplicate continuation", err)
	}
	if retry.ID == pageID || retry.ParentID != "" || retry.AssignedEmployeeID != "bot_reviewer" {
		t.Fatal("retry revived old task or lost member", retry)
	}
	e.CancelTask(ctx, retry.ID)
}
func TestInterruptRejectsStaleRunAndDoesNotRewriteCompletedTask(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "exact", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Exact attempt"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "new-attempt", TaskID: child.ID, EmployeeID: child.AssignedEmployeeID, ModelID: "offline", ThinkingLevel: "off", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InterruptTask(ctx, child.ID, InterruptRequest{ExpectedRunID: "old-attempt"}); !errors.Is(err, store.ErrControlConflict) {
		t.Fatal("stale request accepted", err)
	}
	control, _ := s.TaskControl(ctx, child.ID)
	if control.UserInterrupted {
		t.Fatal("stale request changed control")
	}
	if err := s.FinalizeTask(ctx, child.ID, "new-attempt", core.TaskCompleted, core.RunSettled, "Already complete", "", nil); err != nil {
		t.Fatal(err)
	}
	done, err := e.InterruptTask(ctx, child.ID, InterruptRequest{ExpectedRunID: "old-attempt"})
	if err != nil || done.Status != core.TaskCompleted || done.ResultSummary != "Already complete" {
		t.Fatal(done, err)
	}
}
func TestTeamStopLeavesDirectConversationAlone(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	direct := &core.Task{ID: "direct-safe", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Independent chat"}
	if err := s.CreateTask(ctx, direct); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	j := e.newJobLocked(ctx, direct)
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.jobs, direct.ID); j.cancel(); e.mu.Unlock() }()
	_, tasks, err := e.beginStop(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	defer e.endStop(parent.ProjectID)
	if j.ctx.Err() != nil {
		t.Fatal("team stop cancelled independent direct conversation")
	}
	for _, task := range tasks {
		if task.ID == direct.ID {
			t.Fatal("team stop included direct task")
		}
	}
}

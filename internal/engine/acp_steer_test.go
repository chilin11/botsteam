package engine

import (
	"context"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestACPDirectSteerIsQueuedMidTurn(t *testing.T) {
	ctx := context.Background()
	e, s, root, j := planFixtureAs(t, core.ModeDirect, "bot_researcher")
	e.mu.Lock()
	j.admitted = &core.Employee{ProviderID: core.ACPProviderID}
	e.mu.Unlock()
	e.TaskView(root)
	if root.SteerAfterTurn {
		t.Fatal("live ACP task still advertised next-turn-only input")
	}
	if receipt, err := e.SteerTask(ctx, root.ID, SteerRequest{Message: "follow up"}); err != nil || receipt == nil || receipt.Status != "queued" {
		t.Fatalf("mid-turn ACP steer rejected: %+v %v", receipt, err)
	}
	_ = s
}

func TestTeamSteerReachesLiveACPMember(t *testing.T) {
	ctx := context.Background()
	e, s, root, leader := planFixture(t)
	child := &core.Task{ID: "research", ProjectID: root.ProjectID, ParentID: root.ID, AssignedEmployeeID: "bot_researcher", Mode: core.ModeDirect, Title: "Research"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	leader.phase = "waiting_children"
	job := e.newJobLocked(ctx, child)
	job.runID, job.admitted = "research-run", &core.Employee{ProviderID: core.ACPProviderID}
	e.activeRuns[child.ID] = &piruntime.Client{}
	e.mu.Unlock()
	t.Cleanup(func() {
		e.mu.Lock()
		delete(e.activeRuns, child.ID)
		delete(e.jobs, child.ID)
		job.cancel()
		e.mu.Unlock()
	})
	res, err := e.SteerTask(ctx, root.ID, SteerRequest{Message: "new requirement"})
	if err != nil || res.Status != "queued" {
		t.Fatalf("leader steer: %+v %v", res, err)
	}
	events, err := s.ListEvents(ctx, root.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	for _, ev := range events {
		queued = queued || ev.Type == "steer_recipient_queued"
	}
	if !queued {
		t.Fatal("live ACP member was skipped as a Steer recipient")
	}
	prompt, err := e.appendQueuedSteers(ctx, root.ID, "resume", "Leader resumes")
	if err != nil || !strings.Contains(prompt, "new requirement") {
		t.Fatalf("coordinator lost the supplement: %v", err)
	}
}

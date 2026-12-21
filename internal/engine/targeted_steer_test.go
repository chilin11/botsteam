package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"strings"
	"testing"
)

func TestTargetedSteerOnlyOneMemberAndCoordinator(t *testing.T) {
	e, s, parent, leader := planFixture(t)
	ctx := t.Context()
	e.mu.Lock()
	leader.phase = "waiting_children"
	e.mu.Unlock()
	for _, id := range []string{"selected", "other"} {
		child := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
		if err := s.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateTaskStatus(ctx, id, core.TaskRunning); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateRun(ctx, &core.Run{ID: "run_" + id, TaskID: id, EmployeeID: child.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		j := e.newJobLocked(ctx, child)
		j.runID = "run_" + id
		e.activeRuns[id] = &piruntime.Client{}
		e.mu.Unlock()
		t.Cleanup(func() { e.mu.Lock(); defer e.mu.Unlock(); delete(e.jobs, id); delete(e.activeRuns, id); j.cancel() })
	}
	req := SteerRequest{TargetTaskID: "selected", Message: "only UI", TargetRunID: "stale"}
	if _, err := e.SteerTask(ctx, parent.ID, req); err == nil {
		t.Fatal("stale run accepted")
	}
	req.TargetRunID = "run_selected"
	receipt, err := e.SteerTask(ctx, parent.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := s.ClaimSteer(ctx, "selected", "different-run"); err != nil || m != nil {
		t.Fatal("targeted instruction crossed runs", err, m)
	}
	m, err := s.ClaimSteer(ctx, "selected", req.TargetRunID)
	if err != nil || m == nil || m.ID != receipt.RecipientSteerID || m.Message != req.Message {
		t.Fatal(err, m)
	}
	if m, err := s.ClaimSteer(ctx, "other", "run_other"); err != nil || m != nil {
		t.Fatal("broadcast", m, err)
	}
	copy, err := s.ClaimSteer(ctx, parent.ID, "resume")
	if err != nil || copy == nil || !strings.Contains(copy.Message, "selected") || !strings.Contains(copy.Message, req.Message) {
		t.Fatal(copy, err)
	}
	if err := s.UpdateTaskStatus(ctx, "selected", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SteerTask(ctx, parent.ID, req); err == nil {
		t.Fatal("ended member accepted")
	}
	if m, err := s.ClaimSteer(ctx, parent.ID, "resume"); err != nil || m != nil {
		t.Fatal("failed target queued", m, err)
	}
}

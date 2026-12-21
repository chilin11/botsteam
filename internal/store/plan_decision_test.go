package store

import (
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestPlanFirstRollbackAndRecovery(t *testing.T) {
	ctx := t.Context()
	s, err := Open(filepath.Join(t.TempDir(), "atomic.db"))
	execOK(t, err)
	defer s.Close()
	execOK(t, s.migratePlans(ctx))
	historySQL(t, s, `UPDATE employees SET provider_id='offline', model_id='offline-model'`)
	root := &core.Task{ID: "plan", Title: "Plan", ProjectID: "proj_botsteam", Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader", PlanFirst: true}
	execOK(t, s.CreateTask(ctx, root))
	child := &core.Task{ID: "child", ParentID: root.ID, ProjectID: root.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "do"}
	if err = s.CreateTask(ctx, child); err == nil {
		t.Fatal("bypassed plan through raw insert")
	}
	binding, err := s.PlanBinding(ctx, root.ID, []string{child.AssignedEmployeeID}, nil, PlanDirectory{})
	execOK(t, err)
	execOK(t, s.CreateRun(ctx, &core.Run{ID: "proposal", TaskID: root.ID, EmployeeID: root.AssignedEmployeeID, Status: core.RunRunning}))
	payload := `{"plan_id":"p","tasks":[{"key":"work"}]}`
	execOK(t, s.Propose(ctx, root.ID, "proposal", "p", payload, payload, binding, 1))
	if err = s.AwaitPlan(ctx, root.ID, "proposal", 1); err == nil {
		t.Fatal("live run became confirmable")
	}
	execOK(t, s.FinishRun(ctx, "proposal", core.RunAborted, 130, "yield"))
	execOK(t, s.AwaitPlan(ctx, root.ID, "proposal", 1))
	ds, err := s.Drafts(ctx, root.ID)
	execOK(t, err)
	d := ds[0]
	x := PlanDecision{Action: "approve", ID: d.ID, Revision: 1, Digest: d.Digest, RequestID: strings.Repeat("a", 32)}
	historySQL(t, s, `CREATE TRIGGER fail_decision BEFORE INSERT ON task_plan_decisions BEGIN SELECT RAISE(ABORT,'simulated lost decision'); END`)
	if _, err = s.DecidePlan(ctx, d, x, "hash", []*core.Task{child}, payload); err == nil || !strings.Contains(err.Error(), "simulated lost decision") {
		t.Fatal(err)
	}
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE parent_id='plan'`, 0)
	historyCount(t, s, `SELECT count(*) FROM events WHERE type IN ('team_plan','task_created','plan_decision')`, 0)
	historyCount(t, s, `SELECT count(*) FROM task_plan_drafts WHERE state='awaiting_confirmation'`, 1)
	historySQL(t, s, `DROP TRIGGER fail_decision`)
	_, err = s.DecidePlan(ctx, d, x, "hash", []*core.Task{child}, payload)
	execOK(t, err)
	execOK(t, s.RecoverInterruptedRuns(ctx))
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE status='interrupted'`, 2)
	historyCount(t, s, `SELECT count(*) FROM task_plan_drafts WHERE state='approved'`, 1)
	historyCount(t, s, `SELECT count(*) FROM events WHERE type='team_plan'`, 1)
}

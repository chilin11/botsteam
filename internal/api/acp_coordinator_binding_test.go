package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestCoordinatorBindingGate(t *testing.T) {
	task := core.Task{ID: "task", ProjectID: "project", AssignedEmployeeID: "owner", Mode: core.ModeLeader}
	emp := core.Employee{ID: "owner", Role: "leader", ProviderID: core.ACPProviderID, ToolCapabilities: []string{"planning"}}
	project := core.Project{ID: "project", LeaderEmployeeID: "owner"}
	if !isACPCoordinator(&task, &project, &emp, "run") {
		t.Fatal("eligible leader rejected")
	}
	for _, mutate := range []func(*core.Task, *core.Project, *core.Employee){
		func(t *core.Task, _ *core.Project, _ *core.Employee) { t.ParentID = "parent" },
		func(t *core.Task, _ *core.Project, _ *core.Employee) { t.Mode = core.ModeDirect },
		func(t *core.Task, _ *core.Project, _ *core.Employee) { t.Kind = "review" },
		func(t *core.Task, _ *core.Project, _ *core.Employee) { t.AssignedEmployeeID = "other" },
		func(_ *core.Task, p *core.Project, _ *core.Employee) { p.LeaderEmployeeID = "other" },
		func(_ *core.Task, _ *core.Project, e *core.Employee) { e.Role = "worker" },
		func(_ *core.Task, _ *core.Project, e *core.Employee) { e.ProviderID = "pi" },
		func(_ *core.Task, _ *core.Project, e *core.Employee) { e.ToolCapabilities = []string{"files"} },
	} {
		tt, pp, ee := task, project, emp
		mutate(&tt, &pp, &ee)
		s, err := ((*Server)(nil)).PrepareACPCoordinator(t.Context(), &tt, &pp, &ee, "run")
		if err != nil || s.ACPCoordinatorSocket != "" || s.Env != nil || s.Cleanup != nil {
			t.Fatal("binding issued outside role/mode/root/project", s, err)
		}
	}
	if isACPCoordinator(&task, &project, &emp, "") {
		t.Fatal("idle compaction granted coordinator")
	}
}

type testCoordinatorRuntime struct {
	active, reject bool
	calls          atomic.Int32
}

func (r *testCoordinatorRuntime) ACPCoordinatorRunActive(task, run string) bool {
	return task == "task" && run == "run" && r.active
}
func (r *testCoordinatorRuntime) RuntimeTool(ctx context.Context, task, name string, args json.RawMessage) (any, error) {
	if task != "task" {
		panic("wrong host identity")
	}
	r.calls.Add(1)
	if r.reject {
		return nil, errors.New("invalid assignment")
	}
	return true, nil
}

func TestCoordinatorBindingActiveAndOnceAcrossConnections(t *testing.T) {
	r := &testCoordinatorRuntime{}
	ready := false
	b := coordinatorBinding{engine: r, run: permissions.Run{TaskID: "task", RunID: "run", ToolCapabilities: []string{"planning"}}, ready: func() bool { return ready }}
	call := func(name string) error { _, err := b.call(t.Context(), name, json.RawMessage(`{}`)); return err }
	if call("team_list") == nil {
		t.Fatal("before remote activation")
	}
	ready = true
	if call("team_list") == nil {
		t.Fatal("inactive run")
	}
	r.active = true
	b.run.RunID = "other"
	if call("team_list") == nil {
		t.Fatal("stale Run binding")
	}
	b.run.RunID = "run"
	if call("ssh_command") == nil {
		t.Fatal("wrong socket")
	}
	if r.calls.Load() != 0 {
		t.Fatal("unauthorized dispatch")
	}
	if err := call("team_list"); err != nil {
		t.Fatal(err)
	}
	r.reject = true
	if call("delegate_task") == nil {
		t.Fatal("expected rejection")
	}
	r.reject = false
	var successes atomic.Int32
	var wg sync.WaitGroup
	for _, name := range []string{"delegate_task", "delegate_tasks", "workflow_run"} {
		wg.Go(func() {
			if call(name) == nil {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 || r.calls.Load() != 3 || call("team_list") == nil {
		t.Fatal("delegation was replayed or Run was not sealed", successes.Load(), r.calls.Load())
	}
}

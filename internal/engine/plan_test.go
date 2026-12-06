package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func samplePlan() DelegationPlan {
	return DelegationPlan{ID: "page-v1", Summary: "Build then review the real page", Tasks: []PlannedWork{
		{Key: "review", EmployeeID: "bot_reviewer", Title: "Review", Description: "Read and check page", Acceptance: "Report actual findings", DependsOn: []string{"page"}},
		{Key: "page", EmployeeID: "bot_frontend", Title: "Page", Description: "Write page", Acceptance: "Read back actual file"},
	}}
}
func TestPlanTopologyAndValidation(t *testing.T) {
	ordered, err := orderPlan(samplePlan())
	if err != nil || ordered[0].Key != "page" || ordered[1].Key != "review" {
		t.Fatal(ordered, err)
	}
	cases := map[string]func(*DelegationPlan){
		"empty": func(p *DelegationPlan) { p.Tasks = nil }, "too many": func(p *DelegationPlan) {
			for len(p.Tasks) < 9 {
				p.Tasks = append(p.Tasks, p.Tasks[0])
			}
		},
		"duplicate": func(p *DelegationPlan) { p.Tasks[1].Key = "review" }, "missing": func(p *DelegationPlan) { p.Tasks[0].DependsOn = []string{"unknown"} },
		"cycle": func(p *DelegationPlan) { p.Tasks[1].DependsOn = []string{"review"} }, "self": func(p *DelegationPlan) { p.Tasks[0].DependsOn = []string{"review"} },
		"duplicate dependency": func(p *DelegationPlan) { p.Tasks[0].DependsOn = []string{"page", "page"} },
		"acceptance":           func(p *DelegationPlan) { p.Tasks[0].Acceptance = " " }, "brief": func(p *DelegationPlan) { p.Tasks[0].Description = "" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			p := samplePlan()
			change(&p)
			if _, err := orderPlan(p); err == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}

// configureTestRoster gives scheduling fixtures explicit, offline model profiles.
func configureTestRoster(t *testing.T, s *store.Store) {
	t.Helper()
	rows, err := s.ListEmployees(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, emp := range rows {
		emp.ProviderID, emp.ModelID = "offline", "offline-model"
		if err := s.UpsertEmployee(context.Background(), &emp); err != nil {
			t.Fatal(err)
		}
	}
}

// Hold the only execution slot so dispatch can be inspected without launching Pi.
func planFixture(t *testing.T) (*Engine, *store.Store, *core.Task, *job) {
	return planFixtureAs(t, core.ModeLeader, "bot_leader")
}
func planFixtureAs(t *testing.T, mode core.ExecutionMode, member string) (*Engine, *store.Store, *core.Task, *job) {
	t.Helper()
	return planFixtureAt(t, mode, member, nil)
}
func evalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %q: %v", path, err)
	}
	return resolved
}

func planFixtureAt(t *testing.T, mode core.ExecutionMode, member string, workspace *core.WorkspaceRef) (*Engine, *store.Store, *core.Task, *job) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", MaxConcurrentRuns: 1})
	root := evalSymlinks(t, t.TempDir())
	p, _ := s.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if workspace != nil {
		p.ID, p.RootPath, p.Workspace = "proj_remote_fixture", "", workspace
	}
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	release, err := e.acquire(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	parent := &core.Task{ID: "parent", ProjectID: p.ID, AssignedEmployeeID: member, Mode: mode, Title: "Build and review"}
	if err = s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	j := e.newJobLocked(ctx, parent)
	e.mu.Unlock()
	t.Cleanup(func() {
		e.mu.Lock()
		delete(e.jobs, parent.ID)
		j.cancel()
		e.mu.Unlock()
		if err := e.Close(context.Background()); err != nil {
			t.Error(err)
		}
		release()
		s.Close()
	})
	return e, s, parent, j
}
func TestDelegatePlanAtomicIdempotentAndScoped(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	plan := samplePlan()
	bad := samplePlan()
	bad.Tasks[0].EmployeeID = "frontend"
	if _, err := e.DelegatePlan(ctx, parent.ID, bad); err == nil {
		t.Fatal("guessed ID accepted")
	}
	children, _ := s.ListSubtasks(ctx, parent.ID)
	events, _ := s.ListEventsForProject(ctx, parent.ProjectID, 0, 100)
	if len(children) != 0 || len(events) != 0 {
		t.Fatal("invalid plan left partial children/events")
	}
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil || again.Tasks[0].TaskID != receipt.Tasks[0].TaskID {
		t.Fatal("retry duplicated plan", err)
	}
	children, _ = s.ListSubtasks(ctx, parent.ID)
	events, _ = s.ListEventsForProject(ctx, parent.ProjectID, 0, 100)
	created, plans := 0, 0
	for _, event := range events {
		if event.Type == "task_created" {
			created++
		}
		if event.Type == "team_plan" {
			plans++
		}
	}
	if len(children) != 2 || created != 2 || plans != 1 {
		t.Fatal("duplicate task/event", len(children), created, plans)
	}
	review, _ := s.GetTask(ctx, receipt.Tasks[1].TaskID)
	if len(review.DependencyTaskIDs) != 1 || review.DependencyTaskIDs[0] != receipt.Tasks[0].TaskID {
		t.Fatal("dependency not resolved to task ID", review)
	}
	plan.Summary = "Changed work"
	if _, err = e.DelegatePlan(ctx, parent.ID, plan); err == nil {
		t.Fatal("changed retry accepted")
	}
}
func TestDelegatePlanFencesAndBudget(t *testing.T) {
	for _, name := range []string{"stopping", "cancelled", "terminal", "worker", "direct", "leader target", "closed", "budget"} {
		t.Run(name, func(t *testing.T) {
			mode, member := core.ModeLeader, "bot_leader"
			if name == "worker" {
				member = "bot_frontend"
			}
			if name == "direct" {
				mode = core.ModeDirect
			}
			e, s, parent, j := planFixtureAs(t, mode, member)
			ctx := context.Background()
			plan := samplePlan()
			switch name {
			case "stopping":
				e.mu.Lock()
				e.stopping[parent.ProjectID] = true
				e.mu.Unlock()
			case "cancelled":
				j.cancel()
			case "terminal":
				s.FinalizeTask(ctx, parent.ID, "", core.TaskCancelled, core.RunAborted, "stopped", "", nil)
			case "leader target":
				plan.Tasks[1].EmployeeID = "bot_leader"
			case "closed":
				e.mu.Lock()
				e.closed = true
				e.mu.Unlock()
				defer func() { e.mu.Lock(); e.closed = false; e.mu.Unlock() }()
			case "budget":
				for i := 0; i < 31; i++ {
					child := &core.Task{ID: core.NewID("prior"), ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Title: "prior", Mode: core.ModeDirect}
					if err := s.CreateTask(ctx, child); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil {
				t.Fatal("fence bypassed")
			}
		})
	}
	e, _, parent, _ := planFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.DelegatePlan(ctx, parent.ID, samplePlan()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestDependencyDeliveriesCarryActualVersionAndFailureBlocks(t *testing.T) {
	for _, status := range []core.TaskStatus{core.TaskCompleted, core.TaskFailed, core.TaskCancelled} {
		t.Run(string(status), func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := context.Background()
			dep := &core.Task{ID: "upstream", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Page"}
			if err := s.CreateTask(ctx, dep); err != nil {
				t.Fatal(err)
			}
			handoff := BuildHandoff(dep.ID, dep.AssignedEmployeeID, "", "Actual delivery marker", "", []string{"index.html"}, "read performed", "", 1)
			runStatus := core.RunSettled
			if status == core.TaskFailed {
				runStatus = core.RunFailed
			}
			if status == core.TaskCancelled {
				runStatus = core.RunAborted
			}
			if err := s.FinalizeTaskWithReply(ctx, dep.ID, "", status, runStatus, handoff.Summary, "", handoff, handoff.Summary); err != nil {
				t.Fatal(err)
			}
			child := &core.Task{ID: "downstream", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Review", DependencyTaskIDs: []string{dep.ID}}
			if err := s.CreateTask(ctx, child); err != nil {
				t.Fatal(err)
			}
			wait, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			err := e.waitDependencies(wait, child)
			p, _ := s.GetProject(ctx, parent.ProjectID)
			emp, _ := s.GetEmployee(ctx, child.AssignedEmployeeID)
			prompt, _, _, assembleErr := e.assemble(ctx, child, p, emp, p.RootPath)
			if status != core.TaskCompleted {
				if err == nil || assembleErr == nil {
					t.Fatal("failed dependency executed")
				}
				if err = e.ExecuteTask(ctx, child.ID); err == nil {
					t.Fatal("failed dependency started execution")
				}
				latest, _ := s.GetTask(ctx, child.ID)
				if latest.Status != core.TaskFailed {
					t.Fatal("downstream did not fail closed", latest.Status)
				}
				return
			}
			if err != nil || assembleErr != nil || !strings.Contains(prompt.full, `"dependency_deliveries"`) || !strings.Contains(prompt.full, "Actual delivery marker") || !strings.Contains(prompt.full, `"revision":1`) {
				t.Fatal(prompt.full, err, assembleErr)
			}
		})
	}
}

func TestPlanChildrenInheritParentCancellation(t *testing.T) {
	e, s, parent, j := planFixture(t)
	receipt, err := e.DelegatePlan(context.Background(), parent.ID, samplePlan())
	if err != nil {
		t.Fatal(err)
	}
	j.cancel()
	deadline := time.Now().Add(time.Second)
	for _, node := range receipt.Tasks {
		for {
			child, _ := s.GetTask(context.Background(), node.TaskID)
			if child.Status == core.TaskCancelled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("child survived parent cancellation", child.Status)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestSingleDelegationSharesPlanBudget(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	for i := 0; i < 32; i++ {
		child := &core.Task{ID: core.NewID("prior"), ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Title: "prior", Mode: core.ModeDirect}
		if err := s.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "Extra", "Do not dispatch", nil); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatal("single assignment bypassed budget", err)
	}
}

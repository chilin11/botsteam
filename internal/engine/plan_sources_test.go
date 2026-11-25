package engine

import (
	"context"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestBatchUsesEarlierDecisionWithoutRebriefing(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	const decision = "Use stable item IDs, not row offsets."
	seed := func(owner string, done bool) string {
		t.Helper()
		task := &core.Task{ID: core.NewID("task"), ParentID: owner, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_architect", Mode: core.ModeDirect, Title: "Identify contract"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		if done {
			h := BuildHandoff(task.ID, task.AssignedEmployeeID, "", decision, "", nil, "contract.go:18", "", 1)
			if err := s.FinalizeTask(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, decision, "", h); err != nil {
				t.Fatal(err)
			}
		}
		return task.ID
	}
	source, pending := seed(parent.ID, true), seed(parent.ID, false)
	foreign := seed(seed("", false), true) // same project, different root
	plan := DelegationPlan{ID: "implement", Summary: "Apply decided contract", Tasks: []PlannedWork{
		{Key: "fe", EmployeeID: "bot_frontend", Title: "Client", Description: "Update client", Acceptance: "Selection persists", DependencyTaskIDs: []string{source}},
		{Key: "be", EmployeeID: "bot_backend_senior", Title: "Server", Description: "Update response", Acceptance: "Return item identity"},
	}}
	for _, invalid := range [][]string{{pending}, {foreign}, {"missing"}, {source, source}, make([]string, 17)} {
		plan.Tasks[1].DependencyTaskIDs = invalid
		if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil {
			t.Fatalf("accepted invalid external sources: %v", invalid)
		}
		if children, err := s.ListSubtasks(ctx, parent.ID); err != nil || len(children) != 2 {
			t.Fatal("partial batch", children, err)
		}
		if receipt, err := s.TaskPlan(ctx, parent.ID, plan.ID); err != nil || receipt != "" {
			t.Fatal("invalid receipt persisted", receipt, err)
		}
	}
	plan.Tasks[1].DependencyTaskIDs = []string{source}
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.GetProject(ctx, parent.ProjectID)
	if err != nil || len(receipt.Tasks) != 2 {
		t.Fatal(receipt, err)
	}
	for _, node := range receipt.Tasks {
		child, err := s.GetTask(ctx, node.TaskID)
		if err != nil || child == nil || len(child.DependencyTaskIDs) != 1 || child.DependencyTaskIDs[0] != source || strings.Contains(child.Description, decision) {
			t.Fatal("expected only a reference in the task", child, err)
		}
		emp, err := s.GetEmployee(ctx, node.EmployeeID)
		if err != nil {
			t.Fatal(err)
		}
		prompt, _, _, err := e.assemble(ctx, child, project, emp, project.RootPath)
		if err != nil || len(prompt.dependencies) != 1 || strings.Contains(prompt.context, decision) {
			t.Fatalf("duplicate or missing upstream context for %s: %v, %+v", node.Key, err, prompt.dependencies)
		}
		for _, message := range []string{prompt.full, newTurnPrompt(child, prompt, nil, "", nil, sessionMarker{})} {
			_, brief, found := strings.Cut(message, "Task goal: "+child.Title+"\n")
			if !found || !strings.Contains(brief, "Upstream conclusions for this assignment") || !strings.Contains(brief, decision) || strings.Count(message, decision) != 1 || !strings.Contains(brief, source) || !strings.Contains(brief, `"revision":1`) || !strings.Contains(brief, "contract.go:18") {
				t.Fatalf("missing or repeated decision in %s assignment: %s", node.Key, brief)
			}
		}
	}
	again, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil || again.Tasks[0].TaskID != receipt.Tasks[0].TaskID {
		t.Fatal("same request not idempotent", again, err)
	}
	plan.Tasks[1].DependencyTaskIDs = nil
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil {
		t.Fatal("changing sources with the same plan_id must conflict")
	}
}

package engine

import (
	"strings"
	"testing"

	"botsteam/internal/core"
)

func testWorkflow() *core.Workflow {
	return &core.Workflow{ID: "wf_0000000000000001", Name: "Build Check", Revision: 3, Steps: []core.WorkflowStep{
		{Key: "build", EmployeeID: "bot_frontend", Title: "Build"},
		{Key: "check", EmployeeID: "bot_reviewer", Title: "Check", Instructions: "Read-only check", DependsOn: []string{"build"}},
	}}
}

func TestWorkflowPlanKeepsTemplateAndFullGoal(t *testing.T) {
	w := testWorkflow()
	briefs, err := stepBriefs(w, []StepBrief{{Key: "build", Brief: "Build the release APK"}})
	if err != nil {
		t.Fatal(err) // check may rely on its saved role
	}
	goal := strings.Repeat("g", 4000) + " TAIL-CONSTRAINT"
	plan := workflowPlan(w, goal, briefs, 2, 3)
	if _, err := orderPlan(plan); err != nil {
		t.Fatalf("plan within limits: %v", err)
	}
	if len(plan.Tasks) != 2 || plan.Tasks[1].EmployeeID != "bot_reviewer" || plan.Tasks[1].DependsOn[0] != "build" {
		t.Fatalf("members/dependencies changed: %+v", plan.Tasks)
	}
	if !strings.Contains(plan.Tasks[0].Description, "TAIL-CONSTRAINT") || !strings.Contains(plan.Tasks[1].Description, "Step role defined in the workflow:\nRead-only check") {
		t.Fatal("goal tail or saved role missing from step brief")
	}
	if other := workflowPlan(w, strings.Repeat("g", 4000)+" OTHER", briefs, 2, 3); other.ID == plan.ID {
		t.Fatal("different goals must not share a plan identity")
	}
	if _, err := stepBriefs(w, nil); err == nil || !strings.Contains(err.Error(), "missing: build") {
		t.Fatalf("missing brief not reported: %v", err)
	}
	for _, bad := range [][]StepBrief{{{Key: "nope", Brief: "x"}}, {{Key: "build", Brief: "a"}, {Key: "build", Brief: "b"}}} {
		if _, err := stepBriefs(w, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestWorkflowLoopOutcomeAndCatalogRevocation(t *testing.T) {
	cases := []struct {
		status    string
		ran       int
		wantError bool
	}{{"COMPLETE", 0, true}, {"COMPLETE", 1, false}, {"BLOCKED", 1, true}, {"CONTINUE", 3, true}, {"", 1, true}}
	for _, c := range cases {
		if got := workflowLoopOutcome(c.status, c.ran, 3); (got != "") != c.wantError {
			t.Errorf("%s ran=%d: %q", c.status, c.ran, got)
		}
	}
	task := &core.Task{ID: "task_1"}
	team := []teamMember{{ID: "bot_frontend"}}
	removed := newTurnPrompt(task, promptPayload{}, team, "", nil, sessionMarker{TeamSHA: "old", Workflows: true})
	if !strings.Contains(removed, `"saved_workflows":{`) || !strings.Contains(removed, `"workflows":[]`) {
		t.Fatal("deleting every workflow must revoke the earlier catalog")
	}
	never := newTurnPrompt(task, promptPayload{}, team, "", nil, sessionMarker{TeamSHA: "old"})
	if strings.Contains(never, "saved_workflows") {
		t.Fatal("sessions that never saw a catalog must not receive one")
	}
}

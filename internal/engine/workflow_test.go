package engine

import (
	"strings"
	"testing"

	"botsteam/internal/core"
)

func testWorkflow() *core.Workflow {
	return &core.Workflow{ID: "wf_0000000000000001", Name: "Build Check", Revision: 3, Steps: []core.WorkflowStep{
		{Key: "build", EmployeeID: "bot_frontend", Title: "Build"},
		{Key: "check", EmployeeID: "bot_reviewer", Title: "Check the build", DependsOn: []string{"build"}},
	}}
}

func TestWorkflowPlanKeepsTemplateAndFullGoal(t *testing.T) {
	w := testWorkflow()
	notes, err := stepNotes(w, []StepNote{{Key: "build", Note: "Release variant"}})
	if err != nil {
		t.Fatal(err) // notes are optional; "check" has none
	}
	goal := strings.Repeat("g", 4000) + " TAIL-CONSTRAINT"
	plan := workflowPlan(w, goal, notes, 2, 3)
	if _, err := orderPlan(plan); err != nil {
		t.Fatalf("plan within limits: %v", err)
	}
	if len(plan.Tasks) != 2 || plan.Tasks[1].EmployeeID != "bot_reviewer" || plan.Tasks[1].DependsOn[0] != "build" {
		t.Fatalf("members/dependencies changed: %+v", plan.Tasks)
	}
	if !strings.Contains(plan.Tasks[0].Description, "TAIL-CONSTRAINT") || !strings.Contains(plan.Tasks[0].Description, "Leader's note:\nRelease variant") || !strings.Contains(plan.Tasks[1].Description, "your part: Check the build") || strings.Contains(plan.Tasks[1].Description, "Leader's note") {
		t.Fatal("step brief must carry the full goal, its one-line step and only its own note")
	}
	if other := workflowPlan(w, strings.Repeat("g", 4000)+" OTHER", notes, 2, 3); other.ID == plan.ID {
		t.Fatal("different goals must not share a plan identity")
	}
	if none, err := stepNotes(w, nil); err != nil || len(none) != 0 {
		t.Fatalf("notes must be optional: %v", err)
	}
	for _, bad := range [][]StepNote{{{Key: "nope", Note: "x"}}, {{Key: "build", Note: "a"}, {Key: "build", Note: "b"}}} {
		if _, err := stepNotes(w, bad); err == nil {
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

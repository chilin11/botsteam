package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestCustomRoutingFocusOverridesLegacyAndRefreshesRoster(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	bot := &core.Employee{ID: "custom-sql", Name: "Delta", Role: "backend", ProviderID: "offline", ModelID: "fixture", DispatchFocus: "SQL query plans, not API design.", Instructions: "Old responsibility.\r\n\r\nPrivate detailed instructions.", ToolCapabilities: []string{"files"}}
	project, err := s.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	coord, err := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	var marker sessionMarker
	for _, focus := range []string{bot.DispatchFocus, "Index migrations only.", ""} {
		bot.DispatchFocus = focus
		if err := s.UpsertEmployee(ctx, bot); err != nil {
			t.Fatal(err)
		}
		members, err := e.teamMembers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		prompt, _, _, err := e.assemble(ctx, parent, project, coord, project.RootPath)
		if err != nil {
			t.Fatal(err)
		}
		want := focus
		if want == "" {
			want = "Old responsibility."
		}
		for _, message := range []string{prompt.full, newTurnPrompt(parent, prompt, members, "", nil, marker)} {
			if !strings.Contains(message, `"focus":"`+want+`"`) || strings.Contains(message, "Private detailed instructions.") || strings.Contains(prompt.system, want) {
				t.Fatalf("wrong routing card for %q", want)
			}
		}
		marker.TeamSHA, marker.RulesSHA = contextHashes(prompt, members)
		if strings.Contains(newTurnPrompt(parent, prompt, members, "", nil, marker), `"team_directory"`) {
			t.Fatal("unchanged roster resent")
		}
	}
}

func TestTaskToolNeedsAndNamedReviewDoNotSilentlyReroute(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	for _, bot := range []core.Employee{
		{ID: "report", Role: "backend", DispatchFocus: "Analyze exported reports", ToolCapabilities: []string{"files"}},
		{ID: "live", Role: "backend", DispatchFocus: "Reproduce live UI issues", ToolCapabilities: []string{"browser"}},
		{ID: "off-review", Role: "reviewer", ToolCapabilities: []string{"files"}},
	} {
		bot.Name, bot.ProviderID, bot.ModelID = bot.ID, "offline", "fixture"
		if err := s.UpsertEmployee(ctx, &bot); err != nil {
			t.Fatal(err)
		}
	}
	work := assessedWork("observe", "report", "standard", "Observe live page behavior")
	work.Assessment.RequiredTools = []string{"browser"}
	if _, err := e.delegateSubtask(ctx, parent.ID, work.EmployeeID, work.Title, work.Description, nil, work.Assessment); err == nil || !strings.Contains(err.Error(), "browser") {
		t.Fatal("single dispatch ignored missing browser", err)
	}
	plan := DelegationPlan{ID: "live-plan", Summary: "Check page", Tasks: []PlannedWork{assessedWork("first", "bot_frontend", "routine", "Other page"), work}}
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil || !strings.Contains(err.Error(), "browser") {
		t.Fatal("batch ignored missing browser", err)
	}
	plan.Tasks[1].EmployeeID = "live"
	for _, id := range []string{"missing", "report", "off-review"} {
		plan.Review, plan.ReviewerID = true, id
		if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil {
			t.Fatalf("named ineligible reviewer %s silently replaced", id)
		}
	}
	if rows, err := s.ListSubtasks(ctx, parent.ID); err != nil || len(rows) != 0 {
		t.Fatal("rejected plans must be atomic", rows, err)
	}
	plan.Review, plan.ReviewerID = false, ""
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil || len(receipt.Tasks) != 2 || receipt.Tasks[1].EmployeeID != "live" || strings.Join(receipt.Tasks[1].Assessment.RequiredTools, ",") != "browser" {
		t.Fatal(receipt, err)
	}
}

func TestOrdinaryDelegationAcceptsUserNamedBotsOutsideDefaultDuties(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	tester := assessedWork("fix", "bot_tester", "routine", "User explicitly asked: 让测试改这个脚本")
	tester.Description = "User explicitly chose you: 让测试改这个脚本。 Fix the assigned script, not just reproduce the bug."
	tester.Assessment.RequiredTools = []string{"files"}
	args, err := json.Marshal(map[string]any{"assigned_employee_id": tester.EmployeeID, "title": tester.Title, "description": tester.Description, "assessment": tester.Assessment})
	if err != nil {
		t.Fatal(err)
	}
	result, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", args)
	if err != nil {
		t.Fatal(err)
	}
	assertAssignment := func(id string, work PlannedWork) {
		t.Helper()
		child, err := s.GetTask(ctx, id)
		if err != nil || child == nil || child.ParentID != parent.ID || child.AssignedEmployeeID != work.EmployeeID || child.Kind != "" || !strings.Contains(child.Description, work.Description) {
			t.Fatalf("wrong ordinary assignment for %s: %+v, %v", work.EmployeeID, child, err)
		}
	}
	assertAssignment(result.(map[string]any)["task_id"].(string), tester)

	plan := DelegationPlan{ID: "user-named", Summary: "Use the user's chosen Bots", Tasks: []PlannedWork{
		assessedWork("backend", "bot_designer", "standard", "User asked for Designer to update the API"),
		assessedWork("docs", "bot_reviewer", "routine", "User asked for Reviewer to edit documentation, not to review"),
	}}
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil || len(receipt.Tasks) != len(plan.Tasks) {
		t.Fatal("named batch was rejected or turned into a review gate", receipt, err)
	}
	for i, node := range receipt.Tasks {
		assertAssignment(node.TaskID, plan.Tasks[i])
	}
}

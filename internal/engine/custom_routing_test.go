package engine

import (
	"context"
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

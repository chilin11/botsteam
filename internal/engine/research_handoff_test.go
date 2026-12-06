package engine

import (
	"context"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestResearchHandoffReachesOnlyAffectedAssignments(t *testing.T) {
	ctx := context.Background()
	e, s, parent, _ := planFixture(t)
	project, err := s.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEmployee(ctx, "bot_researcher"); err != nil {
		t.Fatal(err)
	}
	custom := core.Employee{ID: "ecosystem-guide", Name: "技术雷达", Role: "ecosystem scout", ProviderID: "offline", ModelID: "fixture", DispatchFocus: "Compare upstream cache implementations and cite source revisions.", ToolCapabilities: []string{"files"}}
	if err := s.UpsertEmployee(ctx, &custom); err != nil {
		t.Fatal(err)
	}
	coordinator, err := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	leadPrompt, _, _, err := e.assemble(ctx, parent, project, coordinator, project.RootPath)
	if err != nil || !strings.Contains(leadPrompt.context, `"id":"ecosystem-guide"`) || !strings.Contains(leadPrompt.context, custom.DispatchFocus) || strings.Contains(leadPrompt.context, "bot_researcher") {
		t.Fatalf("Coordinator must see the current custom roster, not the deleted preset: %v", err)
	}
	const citation = "example/repo@v1 ui/cache.go#Restore"
	const brief = "Compare, do not copy. Observed: " + citation + " restores warm views. Interpretation: cold snapshots might exist. Unknown: cold path. Check only that premise if it changes the API."
	plan := DelegationPlan{ID: "investigate", Summary: "Resolve cold restore", Tasks: []PlannedWork{{Key: "owner", EmployeeID: custom.ID, Title: "Resolve cold restore", Description: brief, Acceptance: "Report the actual cold path", Assessment: &WorkAssessment{Class: "standard", Reason: "Matches cache-source research focus", RequiredTools: []string{"files"}}}, {Key: "other", EmployeeID: "bot_frontend", Title: "Fix unrelated label", Description: "Correct one label", Acceptance: "Label corrected"}}}
	r, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	check := func(id string, want, absent string) *core.Task {
		t.Helper()
		task, err := s.GetTask(ctx, id)
		if err != nil || task == nil {
			t.Fatal(err)
		}
		emp, err := s.GetEmployee(ctx, task.AssignedEmployeeID)
		if err != nil {
			t.Fatal(err)
		}
		prompt, _, _, err := e.assemble(ctx, task, project, emp, project.RootPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range []string{prompt.full, newTurnPrompt(task, prompt, nil, "", nil, sessionMarker{})} {
			if strings.Count(msg, want) != 1 || (absent != "" && strings.Contains(msg, absent)) {
				t.Fatalf("incorrect source delivery for %s", id)
			}
		}
		return task
	}
	owner := check(r.Tasks[0].TaskID, citation, "")
	check(r.Tasks[1].TaskID, "Correct one label", citation)
	const correction = "Correction: cold restore replays events, not snapshots. Source: example/repo@v1 server/replay.go#Open."
	h := BuildHandoff(owner.ID, owner.AssignedEmployeeID, "", correction, "", nil, "", "", 1)
	if err = s.FinalizeTaskWithReply(ctx, owner.ID, "", core.TaskCompleted, core.RunSettled, correction, "", h, correction); err != nil {
		t.Fatal(err)
	}
	r, err = e.DelegatePlan(ctx, parent.ID, DelegationPlan{ID: "apply", Summary: "Use corrected premise", Tasks: []PlannedWork{{Key: "api", EmployeeID: "bot_backend_senior", Title: "Implement", Description: "Apply the corrected cold-path contract", Acceptance: "No invented snapshot dependency", DependencyTaskIDs: []string{owner.ID}}}})
	if err != nil {
		t.Fatal(err)
	}
	check(r.Tasks[0].TaskID, correction, "cold snapshots might exist")
}

func TestResearchPolicySeparatesObservationAndDeduplicatesChecks(t *testing.T) {
	for _, tc := range []struct {
		text  string
		rules []string
	}{{basePolicy, []string{"observed behavior", "interpretation", "remaining gap", "use the cited location", "not a new search"}}, {leaderPolicy, []string{"delegate it before searching yourself", "one research owner per question", "a custom or cross-functional Bot with better fit takes precedence", "not a required name, role key, ID, or provider", "Do not recreate deleted roles", "If nobody fits", "Do not require live browser control for static docs/source", "your own findings in the affected briefs", "only to affected consumers", "without dispatching implementation"}}} {
		for _, rule := range tc.rules {
			if !strings.Contains(tc.text, rule) {
				t.Errorf("missing research contract: %s", rule)
			}
		}
	}
}

func TestTruncatedSourceNotesKeepRetrievableTaskIdentity(t *testing.T) {
	for _, h := range []*core.HandoffContract{{TestEvidence: strings.Repeat("x", 401)}, {UnresolvedIssues: strings.Repeat("x", 601)}, {ChangedFiles: []string{strings.Repeat("x", 257)}}} {
		d := compactDependency(&core.Task{ID: "source", ResultSummary: "Short conclusion", Handoff: h})
		if !d.Truncated || d.TaskID != "source" {
			t.Fatalf("shortened source not marked for task_result: %+v", d)
		}
	}
	if compactDependency(&core.Task{ID: "source", Handoff: &core.HandoffContract{TestEvidence: "README#restore"}}).Truncated {
		t.Fatal("complete source incorrectly marked truncated")
	}
}

func TestOnlyExecutorCanOwnCompleteAssignment(t *testing.T) {
	ctx := context.Background()
	e, s, parent, _ := planFixture(t)
	rows, err := s.ListEmployees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID != parent.AssignedEmployeeID {
			if err := s.DeleteEmployee(ctx, row.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	executor := core.Employee{ID: "all-work", Name: "Executor", Role: "generalist", ProviderID: "offline", ModelID: "fixture", DispatchFocus: "Own research, frontend, backend and scoped tests end to end.", ToolCapabilities: []string{"files", "shell"}}
	if err = s.UpsertEmployee(ctx, &executor); err != nil {
		t.Fatal(err)
	}
	members, err := e.teamMembers(ctx)
	if err != nil || len(members) != 2 || members[1].ID != executor.ID || members[1].Focus != executor.DispatchFocus || e.reviewGateID(ctx, delegationRoutes{}) != "" {
		t.Fatalf("unexpected minimal roster: %+v %v", members, err)
	}
	child, err := e.delegateSubtask(ctx, parent.ID, executor.ID, "Deliver cache setting", "Compare the upstream reference, implement the API and UI, then run its scoped checks.", nil, &WorkAssessment{Class: "standard", Reason: executor.DispatchFocus, RequiredTools: []string{"files", "shell"}})
	if err != nil || child == nil || child.AssignedEmployeeID != executor.ID {
		t.Fatalf("executor could not own the full task: %+v %v", child, err)
	}
	children, err := s.ListSubtasks(ctx, parent.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("complete assignment should need one child: %+v %v", children, err)
	}
}

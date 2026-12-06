package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func assessedWork(key, member, class, reason string) PlannedWork {
	return PlannedWork{Key: key, EmployeeID: member, Title: "Change " + key, Description: "Own " + key + ".txt", Acceptance: "One focused existing check", Assessment: &WorkAssessment{Class: class, Reason: reason}}
}

func TestWorkAssessmentValidation(t *testing.T) {
	for _, a := range []*WorkAssessment{nil, {Class: "routine", Reason: "Local reversible UI"}, {Class: "standard", Reason: "Bounded module"}, {Class: "complex", Reason: "Auth boundary", Escalates: "task_source"}} {
		if err := a.validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []*WorkAssessment{{Class: "cheap", Reason: "wrong class"}, {Class: "routine", Reason: " "}, {Class: "complex", Reason: strings.Repeat("x", 1025)}, {Class: "routine", Reason: "wrong escalation", Escalates: "task_source"}} {
		plan := DelegationPlan{ID: "invalid", Summary: "Invalid assessment", Tasks: []PlannedWork{assessedWork("one", "bot_frontend", "routine", "placeholder")}}
		plan.Tasks[0].Assessment = a
		if _, err := orderPlan(plan); err == nil {
			t.Fatal("invalid assessment accepted", a)
		}
	}
}

func TestAssessedPlanPreservesExplicitCustomMembersAndFrozenContext(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	custom := &core.Employee{ID: "custom-docs", Name: "Senior in name only", Role: "documentation-specialist", TaskLevel: "junior", ProviderID: "offline", ModelID: "keep-this-model", ThinkingLevel: "high", Instructions: "Own API documentation and examples.", ToolCapabilities: []string{"files"}}
	if err := s.UpsertEmployee(ctx, custom); err != nil {
		t.Fatal(err)
	}
	members, err := e.teamMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, member := range members {
		if member.ID == custom.ID {
			found = member.Level == "junior" && member.Focus == custom.Instructions && strings.Join(member.Tools, ",") == "files"
		}
	}
	if !found {
		t.Fatal("custom specialty/actual tool groups missing from directory")
	}
	plan := DelegationPlan{ID: "assessed", Summary: "Routine changes", Tasks: []PlannedWork{
		assessedWork("docs", custom.ID, "routine", "Matching documentation specialty, clear reversible examples"),
		assessedWork("explicit", "bot_frontend", "routine", "User explicitly requested this senior; do not silently substitute junior"),
	}}
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Tasks) != 2 || receipt.Tasks[0].EmployeeID != custom.ID || receipt.Tasks[1].EmployeeID != "bot_frontend" {
		t.Fatal("explicit/custom target was rerouted", receipt)
	}
	child, _ := s.GetTask(ctx, receipt.Tasks[0].TaskID)
	project, _ := s.GetProject(ctx, parent.ProjectID)
	prompt, _, _, err := e.assemble(ctx, child, project, custom, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.context, `"work_class":"routine"`) || !strings.Contains(prompt.context, `"member_level":"junior"`) || strings.Contains(prompt.system, plan.Tasks[0].Assessment.Reason) {
		t.Fatal("assessment must be task-local, not part of cached system", prompt.context)
	}
	if !strings.Contains(prompt.system, "Selected capability level: junior") {
		t.Fatal("worker lacks its configured level")
	}
	before := promptCacheKey(custom, prompt.system)
	child.Description = "A different routine documentation task"
	owner, err := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	if err != nil || owner == nil {
		t.Fatal("missing real assigning Bot", err)
	}
	owner.Name = "夜班搭档"
	if err = s.UpsertEmployee(ctx, owner); err != nil {
		t.Fatal(err)
	}
	prompt2, _, _, err := e.assemble(ctx, child, project, custom, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range []string{prompt2.full, newTurnPrompt(child, prompt2, nil, "", nil, sessionMarker{})} {
		if !strings.Contains(packet, `"assigned_by":"夜班搭档"`) || strings.Contains(prompt2.system, owner.Name) {
			t.Fatal("assigner display name missing or polluting fixed system")
		}
	}
	if before != promptCacheKey(custom, prompt2.system) {
		t.Fatal("task-local routing changed the fixed cache key")
	}
	unchanged, _ := s.GetEmployee(ctx, custom.ID)
	if unchanged.ModelID != custom.ModelID || unchanged.ProviderID != custom.ProviderID || unchanged.ThinkingLevel != custom.ThinkingLevel {
		t.Fatal("routing changed configured model")
	}
	for _, rule := range []string{"Never reserve an outcome for a role label", "not measured model ability", "matters only among several members with the same responsibility", "Honor the user's explicit member choice", "only exists when the team has several levels"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing grading boundary", rule)
		}
	}
}

// routineMember adds a user-defined junior frontend Bot: escalation only exists
// when a team has several levels for one responsibility, which the default team
// (one Bot per responsibility) no longer seeds.
func routineMember(t *testing.T, s *store.Store) {
	t.Helper()
	now := time.Now().UTC()
	model, err := s.GetEmployee(context.Background(), "bot_frontend")
	if err != nil || model == nil {
		t.Fatal("frontend preset missing", err)
	}
	if err := s.UpsertEmployee(context.Background(), &core.Employee{ID: "bot_frontend_junior", Name: "初级前端", Role: "frontend", TaskLevel: "junior", ProviderID: model.ProviderID, ModelID: model.ModelID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func capabilitySource(t *testing.T, s *store.Store, parent *core.Task, id string, status core.TaskStatus, summary string) *core.Task {
	t.Helper()
	ctx := context.Background()
	routineMember(t, s)
	source := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend_junior", Title: "Partial page", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, source); err != nil {
		t.Fatal(err)
	}
	if store.Terminal(status) {
		h := BuildHandoff(source.ID, source.AssignedEmployeeID, "", summary, "Fixed API contract", []string{"page.html"}, "Focused check already run; model reported", "One unresolved algorithm decision", 1)
		if err := s.FinalizeTask(ctx, source.ID, "", status, core.RunSettled, summary, "", h); err != nil {
			t.Fatal(err)
		}
	}
	return source
}

func TestCapabilityEscalationCopiesHandoffAndHasOneSharedBudget(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	source := capabilitySource(t, s, parent, "task_junior_source", core.TaskFailed, escalationRequiredPrefix+" unresolved cancellation ordering; page.html preserved")
	args := map[string]any{"assigned_employee_id": "bot_frontend", "title": "Resolve remaining ordering", "description": "Continue page.html; reuse the recorded check", "assessment": &WorkAssessment{Class: "complex", Reason: "Concrete cancellation-ordering bottleneck; matching senior continues existing changes", Escalates: source.ID}}
	raw, _ := json.Marshal(args)
	result, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", raw)
	if err != nil {
		t.Fatal(err)
	}
	id := result.(map[string]any)["task_id"].(string)
	child, _ := s.GetTask(ctx, id)
	if child.InputHandoff == nil || child.InputHandoff.SourceTaskID != source.ID || child.InputHandoff.ChangedFiles[0] != "page.html" || child.InputHandoff.APISpec != "Fixed API contract" {
		t.Fatal("persisted source handoff not copied", child)
	}
	again, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", raw)
	if err != nil || again.(map[string]any)["task_id"] != id {
		t.Fatal("same single call was not idempotent", err)
	}
	work := assessedWork("again", "bot_frontend", "complex", "Try another plan ID")
	work.Assessment.Escalates = source.ID
	if _, err := e.DelegatePlan(ctx, parent.ID, DelegationPlan{ID: "new-id", Summary: "Must not repeat", Tasks: []PlannedWork{work}}); err == nil {
		t.Fatal("multi-plan path reset single escalation budget")
	}
	other := capabilitySource(t, s, parent, "task_other_source", core.TaskFailed, escalationRequiredPrefix+" specific unresolved decision")
	work.Assessment.Escalates = other.ID
	second := work
	second.Key = "second"
	if _, err := e.DelegatePlan(ctx, parent.ID, DelegationPlan{ID: "duplicate-source", Summary: "Must be atomic", Tasks: []PlannedWork{work, second}}); err == nil {
		t.Fatal("two continuations of one source accepted in a single plan")
	}
	children, _ := s.ListSubtasks(ctx, parent.ID)
	if len(children) != 3 {
		t.Fatalf("invalid/repeated escalation left partial work: %d", len(children))
	}
}

func TestCapabilityEscalationRejectsRunningEnvironmentAndInterruptedWork(t *testing.T) {
	for _, name := range []string{"running", "environment", "cancelled", "foreign", "live-writer", "not-higher", "re-escalation"} {
		t.Run(name, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := context.Background()
			status, summary := core.TaskFailed, escalationRequiredPrefix+" unresolved decision after a focused attempt"
			if name == "running" {
				status = core.TaskPending
			}
			if name == "cancelled" {
				status = core.TaskCancelled
			}
			if name == "environment" {
				summary = "Execution failed: network or missing tool"
			}
			sourceParent := parent
			if name == "foreign" {
				sourceParent = &core.Task{ProjectID: parent.ProjectID}
			}
			source := capabilitySource(t, s, sourceParent, "task_source", status, summary)
			if name == "live-writer" {
				e.mu.Lock()
				j := e.newJobLocked(ctx, source)
				e.mu.Unlock()
				defer func() { e.mu.Lock(); delete(e.jobs, source.ID); j.cancel(); e.mu.Unlock() }()
			}
			if name == "re-escalation" {
				// An old continuation remains in the audit log even if the profile level was later changed.
				prior := &core.Task{ID: "prior-continuation", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend_junior", Title: "Prior continuation", Mode: core.ModeDirect}
				payload, _ := json.Marshal(PlanReceipt{ID: "prior", Tasks: []PlanNode{{TaskID: source.ID, Level: "junior", Assessment: &WorkAssessment{Class: "complex", Reason: "prior", Escalates: "ancestor"}}}})
				if err := s.CreateTaskPlan(ctx, []*core.Task{prior}, string(payload)); err != nil {
					t.Fatal(err)
				}
			}
			member := "bot_frontend"
			if name == "not-higher" {
				member = "bot_frontend_junior"
			}
			work := assessedWork("upgrade", member, "complex", "Specific capability blocker")
			work.Assessment.Escalates = source.ID
			if _, err := e.DelegatePlan(ctx, parent.ID, DelegationPlan{ID: "upgrade", Summary: "Unsafe source", Tasks: []PlannedWork{work}}); err == nil {
				t.Fatal("unsafe escalation accepted")
			}
		})
	}
}

func TestCapabilityReportFailsWorkButSettlesRunAndBlocksDependencies(t *testing.T) {
	ctx := context.Background()
	e, s := offlineEngine(t, func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		return RunSetup{Env: map[string]string{"BOTSTEAM_TEST_FINAL_TEXT": escalationRequiredPrefix + " cancellation ordering unresolved; focused check failed"}}, nil
	})
	parent := &core.Task{ID: "capability-parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Parent"}
	if err := s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	routineMember(t, s)
	child := &core.Task{ID: "capability-child", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend_junior", Mode: core.ModeDirect, Title: "Bounded work"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteTask(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	settled, _ := s.GetTask(ctx, child.ID)
	run, _ := s.GetLatestRunByTask(ctx, child.ID)
	if settled.Status != core.TaskFailed || run == nil || run.Status != core.RunSettled || settled.Handoff == nil || !strings.HasPrefix(settled.ResultSummary, escalationRequiredPrefix) {
		t.Fatalf("capability report became success or infrastructure failure: task=%+v run=%+v", settled, run)
	}
	downstream := &core.Task{ID: "downstream", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Do not consume incomplete work", DependencyTaskIDs: []string{child.ID}}
	if err := s.CreateTask(ctx, downstream); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteTask(ctx, downstream.ID); err == nil {
		t.Fatal("incomplete outcome consumed as a successful dependency")
	}
	if run, _ := s.GetLatestRunByTask(ctx, downstream.ID); run != nil {
		t.Fatal("blocked downstream started a model")
	}
}

// Real Leader runs filled the optional field with placeholders (":none") under
// strict function calling; that must mean ordinary new work, not an escalation.
func TestEscalationPlaceholderMeansNewWork(t *testing.T) {
	for _, placeholder := range []string{"", " ", ":none", "none", "null", "N/A", "-"} {
		a := &WorkAssessment{Class: "standard", Reason: "Matching frontend member", Escalates: placeholder}
		if err := a.validate(); err != nil || a.Escalates != "" {
			t.Fatalf("placeholder %q: err=%v escalates=%q", placeholder, err, a.Escalates)
		}
	}
	real := &WorkAssessment{Class: "standard", Reason: "Continue", Escalates: " task_0123456789abcdef "}
	if err := real.validate(); err == nil || !strings.Contains(err.Error(), "omit it for new work") {
		t.Fatalf("a real escalation ID must still require complex: %v", err)
	}
	if real.Escalates != "task_0123456789abcdef" {
		t.Fatalf("real ID must be kept trimmed: %q", real.Escalates)
	}
}

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestLeaderTakeoverCandidatesRespectStopsAndCapabilityEscalation(t *testing.T) {
	rows := []core.Task{
		{ID: "quota", Status: core.TaskFailed},
		{ID: "downstream", Status: core.TaskFailed, DependencyTaskIDs: []string{"quota"}},
		{ID: "good", Status: core.TaskCompleted},
		{ID: "review", Status: core.TaskFailed, Kind: core.TaskKindReview},
		{ID: "stopped", Status: core.TaskFailed, Control: &core.TaskControl{UserInterrupted: true}},
		{ID: "blocked", Status: core.TaskFailed, DependencyTaskIDs: []string{"stopped"}},
		{ID: "transitive", Status: core.TaskFailed, DependencyTaskIDs: []string{"blocked"}},
		{ID: "cancelled", Status: core.TaskCancelled},
		{ID: "interrupted", Status: core.TaskInterrupted},
		{ID: "replaced", Status: core.TaskFailed, Control: &core.TaskControl{ReplacementID: "explicit-user-continuation"}},
		{ID: "capability", ParentID: "parent", Status: core.TaskFailed, ResultSummary: escalationRequiredPrefix + " unresolved design decision"},
		{ID: "capability-dependency", Status: core.TaskFailed, DependencyTaskIDs: []string{"capability"}},
	}
	got := leaderTakeoverCandidates(rows, nil)
	if len(got) != 3 || got[0].ID != "quota" || got[1].ID != "downstream" || got[2].ID != "review" {
		t.Fatalf("wrong takeover scopes: %+v", got)
	}
	packet, _ := leaderTakeoverPacket(rows, nil, nil, nil)
	if len(packet) != 3 || packet[2].Kind != core.TaskKindReview || !strings.Contains(leaderPolicy, "kind=review or read_only=true stays read-only") {
		t.Fatal("review takeover lost its read-only/self-check contract", packet)
	}
	for _, control := range []*core.TaskControl{{DispatchPaused: true}, {UserInterrupted: true}, {BlockedBy: "stopped"}, {ReplacementID: "next"}} {
		if got := leaderTakeoverCandidates(rows, control); len(got) != 0 {
			t.Fatal("parent stop/replacement was bypassed", got)
		}
	}
}

func TestLeaderTakeoverPacketIsBoundedAndKeepsEveryTaskReference(t *testing.T) {
	var rows []core.Task
	for i := 0; i < 32; i++ {
		rows = append(rows, core.Task{ID: fmt.Sprintf("task_%02d", i), AssignedEmployeeID: "worker", Status: core.TaskFailed, Title: "Original scope", Description: strings.Repeat("\x01", 12000)})
	}
	packet, omitted := leaderTakeoverPacket(rows, nil, nil, nil)
	raw, err := json.Marshal(packet)
	if err != nil || len(raw) > 16*1024 || len(omitted) == 0 {
		t.Fatal("takeover budget not enforced", len(raw), err)
	}
	seen := map[string]bool{}
	for _, work := range packet {
		entry, _ := json.Marshal(work)
		if len(entry) > 4096 || !work.Truncated || work.Title != "Original scope" {
			t.Fatal("invalid bounded work item", len(entry), work)
		}
		seen[work.TaskID] = true
	}
	for _, id := range omitted {
		if seen[id] {
			t.Fatal("duplicate task reference", id)
		}
		seen[id] = true
	}
	if len(seen) != len(rows) {
		t.Fatal("a failed scope silently disappeared", len(seen))
	}
}

func TestLeaderTakeoverUsesSettledReplyInsteadOfEarlierStream(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	child := &core.Task{ID: "settled-member", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Finish package"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, child.ID, "old-run", "text_delta", "OUTDATED_STREAM"); err != nil {
		t.Fatal(err)
	}
	const reply = "Saved changes, pending package check. FINAL_REPLY_ONLY"
	const reason = "Completion not confirmed: checklist items [2] remain open after re-check."
	if err := s.FinalizeTaskWithReply(ctx, child.ID, "", core.TaskFailed, core.RunSettled, reason, reason, nil, reply); err != nil {
		t.Fatal(err)
	}
	for _, resume := range []func(context.Context, *core.Task, map[string]string, string) (string, map[string]string, error){e.resumeWithReads, e.structuredResume} {
		prompt, _, err := resume(ctx, parent, nil, "")
		if err != nil || !strings.Contains(prompt, `"reply_available":true`) || !strings.Contains(prompt, reason) || strings.Contains(prompt, "partial_output_chars") || strings.Contains(prompt, "OUTDATED_STREAM") || strings.Contains(prompt, "FINAL_REPLY_ONLY") {
			t.Fatal(err, prompt)
		}
	}
	value, err := e.RuntimeTool(ctx, parent.ID, "task_result", json.RawMessage(`{"task_id":"settled-member"}`))
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	if result["status"] != core.TaskFailed || result["reply"] != reply || result["partial_output"] != nil || result["trust"] != "model_reported_unverified" {
		t.Fatal(result)
	}
}

func TestLeaderFallbackBriefsAndRedispatchGuard(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "task_failed_member", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Finish original page", Description: "ONLY_MEMBER_SCOPE\nAcceptance criteria:\nPreserve the existing heading."}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	handoff := outputHandoff(child.ID, child.AssignedEmployeeID, "Partial file; model request failed")
	handoff.ChangedFiles = []string{"page.html"}
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskFailed, core.RunFailed, "Model quota exhausted", "model error", handoff); err != nil {
		t.Fatal(err)
	}
	project, _ := s.GetProject(ctx, parent.ProjectID)
	leader, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	fresh, _, _, err := e.assemble(ctx, parent, project, leader, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	resumed, _, err := e.resumePromptSince(ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{fresh.full, resumed} {
		for _, field := range []string{`"leader_takeover_tasks":[`, child.ID, "ONLY_MEMBER_SCOPE", "Preserve the existing heading.", "page.html", "Model quota exhausted"} {
			if !strings.Contains(prompt, field) {
				t.Fatal("takeover lost original scope or partial delivery", field)
			}
		}
	}
	if strings.Contains(fresh.system, "ONLY_MEMBER_SCOPE") || !strings.Contains(resumeInstruction, "finish that remaining scope YOURSELF") {
		t.Fatal("task data entered system or resume does not require direct takeover")
	}
	if _, err := e.delegateSubtask(ctx, parent.ID, "bot_frontend", "Repeat", "Retry failed model", nil, nil); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("single delegation bypassed takeover", err)
	}
	plan := DelegationPlan{ID: "retry-failed-scope", Summary: "Try again", Tasks: []PlannedWork{assessedWork("repeat", "bot_frontend", "routine", "Same scope")}}
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("batch delegation bypassed takeover", err)
	}
	children, _ := s.ListSubtasks(ctx, parent.ID)
	if len(children) != 1 || children[0].Status != core.TaskFailed {
		t.Fatal("fallback created a worker retry or rewrote failure history", children)
	}
	args, _ := json.Marshal(map[string]string{"task_id": child.ID})
	value, err := e.RuntimeTool(ctx, parent.ID, "task_result", args)
	if err != nil || value.(map[string]any)["description"] != child.Description {
		t.Fatal("Leader cannot fetch the full original brief", err)
	}
	other := &core.Task{ID: "task_other_chat", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Other chat", Description: "PRIVATE_OTHER_CHAT"}
	if err := s.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}
	args, _ = json.Marshal(map[string]string{"task_id": other.ID})
	value, err = e.RuntimeTool(ctx, parent.ID, "task_result", args)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := value.(map[string]any)["description"]; ok {
		t.Fatal("fallback expanded access to another chat's original request")
	}
}

func TestWaitChildrenWaitsForTerminalJobCleanup(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "task_child_cleanup", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Failed work"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskFailed, core.RunFailed, "quota", "quota", nil); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.jobs[child.ID] = &job{}
	e.mu.Unlock()
	wait, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	err := e.waitChildren(wait, parent.ID)
	cancel()
	e.mu.Lock()
	delete(e.jobs, child.ID)
	e.signalLocked()
	e.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("Leader resumed while a terminal child was still cleaning up", err)
	}
	if err := e.waitChildren(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLeaderTakeoverGuardPrecedesStoredPlanReplay(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "task_failed_plan", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Original work"}
	receipt, _ := json.Marshal(PlanReceipt{ID: "old-failed-plan", Hash: "stored-receipt", Tasks: []PlanNode{{Key: "work", TaskID: child.ID, EmployeeID: child.AssignedEmployeeID}}})
	if err := s.CreateTaskPlan(ctx, []*core.Task{child}, string(receipt)); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskFailed, core.RunFailed, "Model quota exhausted", "quota", nil); err != nil {
		t.Fatal(err)
	}
	plan := DelegationPlan{ID: "old-failed-plan", Summary: "Repeat old plan", Tasks: []PlannedWork{assessedWork("work", "bot_frontend", "routine", "Original work")}}
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("stored-plan lookup bypassed the Leader takeover gate", err)
	}
}

// A member's confirmed decision constrains the Leader who takes over its scope;
// transport abandonment is not a user's decision.
func TestLeaderTakeoverCarriesUserDecisions(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "task_decision_child", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Process scratch cache", Description: "Clean scratch cache if needed"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	j := e.newJobLocked(ctx, child)
	j.runID, j.phase = "run_decision", "running"
	e.mu.Unlock()
	q, err := e.CreateQuestion(ctx, child.ID, j.runID, "ask_keep", QuestionInput{Question: "Remove cache?", Options: []QuestionOption{{Label: "Remove"}, {Label: "Keep"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.ResolveQuestion(ctx, q.ID, child.ID, j.runID, QuestionAnswer{Text: "KEEP_CACHE_USER_DECISION"}); err != nil {
		t.Fatal(err)
	}
	choice, err := e.CreateQuestion(ctx, child.ID, j.runID, "ask_scope", QuestionInput{Question: "Which scope?", Options: []QuestionOption{{Label: "A", Description: "LOCAL_ONLY_NO_UPLOAD"}, {Label: "B", Description: "UNSELECTED_UPLOAD"}}})
	if err != nil {
		t.Fatal(err)
	}
	index := 0
	if _, err = e.ResolveQuestion(ctx, choice.ID, child.ID, j.runID, QuestionAnswer{ChoiceIndex: &index}); err != nil {
		t.Fatal(err)
	}
	auto, _ := json.Marshal(UserQuestion{ID: "automatic", TaskID: child.ID, RunID: j.runID, Question: "AUTOMATIC_ONLY", Status: "answered", Answer: &QuestionAnswer{Text: autoAnswer}})
	if _, err = s.RecordEvent(ctx, child.ID, j.runID, "question_answered", string(auto)); err != nil {
		t.Fatal(err)
	}
	abandoned, err := e.CreateQuestion(ctx, child.ID, j.runID, "ask_lost", QuestionInput{Question: "LOST_TRANSPORT_QUESTION", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.AbandonQuestion(ctx, child.ID, j.runID, "other_call", abandoned.ID); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("another tool call retired the question", err)
	}
	if _, err = e.AbandonQuestion(ctx, child.ID, j.runID, "ask_lost", abandoned.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ResolveQuestion(ctx, abandoned.ID, child.ID, j.runID, QuestionAnswer{Text: "late"}); err == nil {
		t.Fatal("an abandoned card remained answerable")
	}
	e.cancelRunQuestions(child.ID, j.runID)
	e.mu.Lock()
	delete(e.jobs, child.ID)
	j.cancel()
	e.mu.Unlock()
	if err = s.FinalizeTask(ctx, child.ID, "", core.TaskFailed, core.RunFailed, "Execution failed: quota", "quota", outputHandoff(child.ID, child.AssignedEmployeeID, "Execution failed: quota")); err != nil {
		t.Fatal(err)
	}
	resumed, _, err := e.resumePromptSince(ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	project, _ := s.GetProject(ctx, parent.ProjectID)
	leader, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	fresh, _, _, err := e.assemble(ctx, parent, project, leader, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"task_id": child.ID})
	result, err := e.RuntimeTool(ctx, parent.ID, "task_result", args)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	for name, text := range map[string]string{"resume": resumed, "fresh": fresh.full, "task_result": string(raw)} {
		if strings.Count(text, "LOCAL_ONLY_NO_UPLOAD") != 1 || strings.Contains(text, "UNSELECTED_UPLOAD") || strings.Contains(text, "AUTOMATIC_ONLY") || strings.Contains(text, autoAnswer) {
			t.Fatal("takeover did not preserve only the selected constraint", name)
		}
		if !strings.Contains(text, "KEEP_CACHE_USER_DECISION") || strings.Contains(text, "LOST_TRANSPORT_QUESTION") {
			t.Fatal("takeover lost a user decision or treated transport loss as one", name)
		}
	}
	if strings.Contains(fresh.system, "KEEP_CACHE_USER_DECISION") {
		t.Fatal("task data entered the fixed system prompt")
	}
}

// A runtime failure blocks re-delegating that failed scope, not a separate valid
// capability escalation sibling with its existing single-continuation contract.
func TestLeaderTakeoverAllowsSeparateCapabilityEscalation(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	source := capabilitySource(t, s, parent, "task_cap_source", core.TaskFailed, escalationRequiredPrefix+" unresolved algorithm decision")
	quota := capabilitySource(t, s, parent, "task_quota_sibling", core.TaskFailed, "Execution failed: quota exhausted")
	call := func(escalates string) error {
		raw, _ := json.Marshal(map[string]any{"assigned_employee_id": "bot_frontend", "title": "Continue " + escalates, "description": "Continue only that scope", "assessment": &WorkAssessment{Class: "complex", Reason: "Specific unresolved decision", Escalates: escalates}})
		_, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", raw)
		return err
	}
	if err := call(quota.ID); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("quota-failed scope was re-delegated", err)
	}
	if err := call(source.ID); err != nil {
		t.Fatal("unrelated quota failure vetoed a valid escalation", err)
	}
	if err := call(""); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("new ordinary delegation bypassed takeover", err)
	}
	plan := DelegationPlan{ID: "mixed", Summary: "Mixed", Tasks: []PlannedWork{assessedWork("x", "bot_frontend", "routine", "new work")}}
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); !errors.Is(err, errLeaderTakeoverRequired) {
		t.Fatal("batch ordinary work bypassed takeover", err)
	}
}

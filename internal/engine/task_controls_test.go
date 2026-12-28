package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestChecklistRecheckScopeAndInterruption(t *testing.T) {
	e, s, task, j := planFixture(t)
	a := &attemptRun{e: e, t: task, j: j, finalText: "done"}
	set := func(raw string) {
		t.Helper()
		if _, err := s.RecordEvent(j.ctx, task.ID, "prior-run", "todo_update", raw); err != nil {
			t.Fatal(err)
		}
	}
	const pending = `{"todos":[{"content":"PRIVATE","status":"pending"},{"content":"withdrawn","status":"cancelled"},{"content":"check","status":"in_progress"}]}`
	set(pending)
	set(`{"todos":[]}`)
	if prompt, failure := a.checklistOutcome(); prompt != "" || failure != "" {
		t.Fatal(prompt, failure)
	}
	set(pending)
	a.nativeACP = true
	if prompt, failure := a.checklistOutcome(); prompt != "" || failure != "" {
		t.Fatal("advisory plan triggered another turn", prompt, failure)
	}
	a.nativeACP = false
	if prompt, failure := a.checklistOutcome(); !strings.Contains(prompt, "[1 3]") || strings.Contains(prompt, "PRIVATE") || failure != "" {
		t.Fatal(prompt, failure)
	}
	if prompt, failure := a.checklistOutcome(); prompt != "" || !strings.Contains(failure, "remain open") {
		t.Fatal(prompt, failure)
	}
	j.checklistRechecked = false
	if _, err := s.InterruptControl(j.ctx, task.ID, "", "stop"); err != nil {
		t.Fatal(err)
	}
	if prompt, failure := a.checklistOutcome(); prompt != "" || j.checklistRechecked || !strings.Contains(failure, "stopped") {
		t.Fatal(prompt, failure)
	}
}

func TestChecklistIgnoresACPPlanAfterSwitchButKeepsPiUpdatesAcrossYields(t *testing.T) {
	e, s, task, j := planFixture(t)
	a := &attemptRun{e: e, t: task, j: j, runID: "resumed-pi", finalText: "done"}
	record := func(run, kind, payload string) {
		t.Helper()
		if _, err := s.RecordEvent(j.ctx, task.ID, run, kind, payload); err != nil {
			t.Fatal(err)
		}
	}
	record("acp", "todo_update", `{"todos":[{"content":"Old plan","status":"in_progress"}]}`)
	record("acp", "model_fallback", `{"from_provider":"antigravity-acp"}`)
	j.fallback = &modelFallback{FromProvider: core.ACPProviderID}
	if prompt, failure := a.checklistOutcome(); prompt != "" || failure != "" || j.checklistRechecked {
		t.Fatal("advisory plan became mandatory", prompt, failure)
	}
	record("first-pi", "todo_update", `{"todos":[{"content":"A","status":"completed"},{"content":"B","status":"pending"}]}`)
	if prompt, failure := a.checklistOutcome(); !strings.Contains(prompt, "[2]") || failure != "" {
		t.Fatal("missing Pi checklist after resume", prompt, failure)
	}
	record("resumed-pi", "todo_update", `{"todos":[]}`)
	if prompt, failure := a.checklistOutcome(); prompt != "" || failure != "" {
		t.Fatal(prompt, failure)
	}
}

func TestIndependentInterruptFencesRedispatchAndExplicitRetry(t *testing.T) {
	e, s, parent, parentJob := planFixture(t)
	ctx := context.Background()
	receipt, err := e.DelegatePlan(ctx, parent.ID, samplePlan())
	if err != nil {
		t.Fatal(err)
	}
	pageID := receipt.Tasks[0].TaskID
	reviewID := receipt.Tasks[1].TaskID
	// This task is waiting for the held workspace lease, so cancellation must not start Pi.
	stopped, err := e.InterruptTask(ctx, pageID, InterruptRequest{})
	if err != nil || stopped.Status != core.TaskCancelled {
		t.Fatal(stopped, err)
	}
	if parentJob.ctx.Err() != nil {
		t.Fatal("child interrupt cancelled Leader")
	}
	c, _ := s.TaskControl(ctx, parent.ID)
	if !c.DispatchPaused {
		t.Fatal("Leader redispatch not fenced")
	}
	if !e.stoppedByUser(ctx, parent) {
		t.Fatal("paused coordinator still eligible for automatic model or account switch")
	}
	project, _ := s.GetProject(ctx, parent.ProjectID)
	leader, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	parent.Control = &core.TaskControl{TaskID: parent.ID} // stale startup snapshot
	prompt, _, _, err := e.assemble(ctx, parent, project, leader, project.RootPath)
	if err != nil || !strings.Contains(prompt.context, `"dispatch_paused":true`) {
		t.Fatal("resumed Leader received stale interruption control", err)
	}
	if _, err = e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "Repeat", "Must not run", nil); err == nil {
		t.Fatal("single redispatch bypassed user fence")
	}
	plan := samplePlan()
	plan.ID = "repeat"
	if _, err = e.DelegatePlan(ctx, parent.ID, plan); err == nil {
		t.Fatal("batch redispatch bypassed user fence")
	}
	child, _ := s.GetTask(ctx, reviewID)
	if err = e.waitDependencies(ctx, child); !errors.Is(err, errDependencyInterrupted) {
		t.Fatal("dependency was not blocked", err)
	}
	if run, _ := s.GetLatestRunByTask(ctx, reviewID); run != nil {
		t.Fatal("blocked dependency started Pi")
	}
	retry, err := e.RetryTask(ctx, pageID, RetryRequest{Revision: stopped.Control.Revision, EmployeeID: "bot_reviewer", Instructions: "Inspect current file before continuing"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.RetryTask(ctx, pageID, RetryRequest{Revision: stopped.Control.Revision})
	if err != nil || again.ID != retry.ID {
		t.Fatal("duplicate continuation", err)
	}
	if retry.ID == pageID || retry.ParentID != "" || retry.AssignedEmployeeID != "bot_reviewer" {
		t.Fatal("retry revived old task or lost member", retry)
	}
	e.CancelTask(ctx, retry.ID)
}
func TestInterruptRejectsStaleRunAndDoesNotRewriteCompletedTask(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "exact", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Exact attempt"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "new-attempt", TaskID: child.ID, EmployeeID: child.AssignedEmployeeID, ModelID: "offline", ThinkingLevel: "off", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InterruptTask(ctx, child.ID, InterruptRequest{ExpectedRunID: "old-attempt"}); !errors.Is(err, store.ErrControlConflict) {
		t.Fatal("stale request accepted", err)
	}
	control, _ := s.TaskControl(ctx, child.ID)
	if control.UserInterrupted {
		t.Fatal("stale request changed control")
	}
	if err := s.FinalizeTask(ctx, child.ID, "new-attempt", core.TaskCompleted, core.RunSettled, "Already complete", "", nil); err != nil {
		t.Fatal(err)
	}
	done, err := e.InterruptTask(ctx, child.ID, InterruptRequest{ExpectedRunID: "old-attempt"})
	if err != nil || done.Status != core.TaskCompleted || done.ResultSummary != "Already complete" {
		t.Fatal(done, err)
	}
}
func TestTeamStopLeavesDirectConversationAlone(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	direct := &core.Task{ID: "direct-safe", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Independent chat"}
	if err := s.CreateTask(ctx, direct); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	j := e.newJobLocked(ctx, direct)
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.jobs, direct.ID); j.cancel(); e.mu.Unlock() }()
	_, tasks, err := e.beginStop(ctx, parent.ProjectID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer e.endStop(parent.ProjectID)
	if j.ctx.Err() != nil {
		t.Fatal("team stop cancelled independent direct conversation")
	}
	for _, task := range tasks {
		if task.ID == direct.ID {
			t.Fatal("team stop included direct task")
		}
	}
}

func TestLeaderContinuationKeepsTeamModeAndDoesNotGrow(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	done := &core.Task{ID: "child-done", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Page"}
	if err := s.CreateTask(ctx, done); err != nil {
		t.Fatal(err)
	}
	h := BuildHandoff(done.ID, done.AssignedEmployeeID, "", "Page finished", "", []string{"web/page.html"}, "Engine observed successful write/edit of the listed changed_files.", "", 1)
	if err := s.FinalizeTask(ctx, done.ID, "", core.TaskCompleted, core.RunSettled, "Page finished", "", h); err != nil {
		t.Fatal(err)
	}
	// Restart recovery marks the Leader interrupted without a user control row.
	if err := s.FinalizeTask(ctx, parent.ID, "", core.TaskInterrupted, core.RunAborted, "", "", nil); err != nil {
		t.Fatal(err)
	}
	first, err := e.RetryTask(ctx, parent.ID, RetryRequest{Instructions: "Also add a footer"})
	if err != nil {
		t.Fatal(err)
	}
	e.CancelTask(ctx, first.ID)
	if first.Mode != core.ModeLeader || first.AssignedEmployeeID != parent.AssignedEmployeeID {
		t.Fatalf("Leader continuation lost team coordination: %s %s", first.Mode, first.AssignedEmployeeID)
	}
	if !strings.Contains(first.Description, `"child-done"`) || !strings.Contains(first.Description, "web/page.html") || !strings.Contains(first.Description, "Prior team deliveries") {
		t.Fatal("completed member deliveries were not carried into the continuation:\n" + first.Description)
	}
	// Chain several continuations: the brief must stay bounded and keep one goal copy.
	source := first
	for i := 0; i < 6; i++ {
		latest, _ := s.GetTask(ctx, source.ID)
		next, err := e.RetryTask(ctx, source.ID, RetryRequest{Revision: latest.Control.Revision, Instructions: fmt.Sprintf("round %d change", i)})
		if err != nil {
			t.Fatal(err)
		}
		e.CancelTask(ctx, next.ID)
		source = next
	}
	if !strings.Contains(source.Description, `"child-done"`) || !strings.Contains(source.Description, "web/page.html") {
		t.Fatal("a chained continuation dropped deliveries finished before the first stop:\n" + source.Description)
	}
	if !strings.HasPrefix(source.Description, parent.Description+continuationMarker) || strings.Count(source.Description, "Explicit user continuation of") != 1 {
		t.Fatal("continuation re-embedded earlier blocks:\n" + source.Description)
	}
	if !strings.Contains(source.Description, "round 5 change") || !strings.Contains(source.Description, "round 4 change") || strings.Contains(source.Description, "round 3 change") {
		t.Fatal("continuation must carry the latest and the previous user changes only:\n" + source.Description)
	}
	if strings.Count(source.Title, "Continue:") != 1 {
		t.Fatal("title prefix repeated", source.Title)
	}
	reassigned, err := e.RetryTask(ctx, done.ID, RetryRequest{EmployeeID: "bot_reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	e.CancelTask(ctx, reassigned.ID)
	if reassigned.Mode != core.ModeDirect {
		t.Fatal("non-Leader continuation must run directly", reassigned.Mode)
	}
}

// A member that failed (e.g. provider 503) while its Leader still waits for the
// rest of the batch is continued in place: the continuation joins the same
// Leader turn instead of queueing behind it, the Leader waits for it, and the
// replaced task is no longer a Leader takeover candidate.
func TestMemberContinuationJoinsWaitingLeaderTurn(t *testing.T) {
	e, s, parent, parentJob := planFixture(t)
	ctx := context.Background()
	failed := &core.Task{ID: "member-failed", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Page"}
	if err := s.CreateTask(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, failed.ID, "", core.TaskFailed, core.RunFailed, "Execution failed: model request failed", "", nil); err != nil {
		t.Fatal(err)
	}
	e.setPhase(parentJob, "waiting_children")
	next, err := e.RetryTask(ctx, failed.ID, RetryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if next.ParentID != parent.ID || next.AssignedEmployeeID != "bot_frontend" || next.Mode != core.ModeDirect {
		t.Fatalf("continuation did not join the waiting Leader turn: %+v", next)
	}
	e.mu.Lock()
	ready, err := e.childrenSettledLocked(ctx, parent.ID)
	child := e.jobs[next.ID]
	e.mu.Unlock()
	if err != nil || ready || child == nil {
		t.Fatal("Leader would resume before the continuation settles", ready, err)
	}
	children, _ := s.ListSubtasks(ctx, parent.ID)
	control, _ := s.TaskControl(ctx, parent.ID)
	for _, candidate := range leaderTakeoverCandidates(children, control) {
		if candidate.ID == failed.ID {
			t.Fatal("replaced member is still a Leader takeover candidate")
		}
	}
	parentJob.cancel()
	<-child.done
	if child.ctx.Err() == nil {
		t.Fatal("stopping the Leader turn must stop the joined continuation")
	}
}

func TestMemberContinuationRefusedWhileLeaderTakesOver(t *testing.T) {
	e, s, parent, parentJob := planFixture(t)
	ctx := context.Background()
	failed := &core.Task{ID: "member-failed", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Page"}
	if err := s.CreateTask(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, failed.ID, "", core.TaskFailed, core.RunFailed, "Execution failed: model request failed", "", nil); err != nil {
		t.Fatal(err)
	}
	e.setPhase(parentJob, "waiting_children")
	if err := e.waitChildren(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	// Every child settled: the Leader is resuming and owns the failed scope.
	if _, err := e.RetryTask(ctx, failed.ID, RetryRequest{}); !errors.Is(err, errLeaderFinishingScope) {
		t.Fatal("continuation duplicated the Leader takeover", err)
	}
	if c, _ := s.TaskControl(ctx, failed.ID); c.ReplacementID != "" {
		t.Fatal("refused continuation left a replacement link")
	}
}

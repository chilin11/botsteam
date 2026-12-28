package engine

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRecapCarriesOnlyThisConversationWithinBudget(t *testing.T) {
	e, s, _, _ := planFixture(t)
	ctx := context.Background()
	a, _ := s.CreateConversation(ctx, "proj_botsteam", "A")
	b, _ := s.CreateConversation(ctx, "proj_botsteam", "B")
	settle := func(id, conv, title, summary string) {
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: title, Description: title + " 详细说明", ConversationID: conv}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, summary, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		settle(fmt.Sprintf("a%d", i), a.ID, fmt.Sprintf("A 第%d轮", i), strings.Repeat("结果", 600))
	}
	settle("b0", b.ID, "B 的请求", "B secret outcome")
	current := &core.Task{ID: "now", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "继续", ConversationID: a.ID}
	if err := s.CreateTask(ctx, current); err != nil {
		t.Fatal(err)
	}
	current, _ = s.GetTask(ctx, current.ID)
	recap, err := e.conversationRecap(ctx, current, "a5")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(recap)
	if len(raw) > recapBudget || len(recap) == 0 || len(recap) > recapTurns || strings.Contains(string(raw), "B secret") || strings.Contains(string(raw), `"a5"`) {
		t.Fatalf("recap must be bounded, same-conversation only and exclude the continuation source: %s", raw)
	}
	if recap[len(recap)-1].TaskID != "a4" || !strings.Contains(recap[len(recap)-1].Request, "详细说明") {
		t.Fatalf("recap must end with the latest prior turn and use the full request: %+v", recap[len(recap)-1])
	}
	child := &core.Task{ID: "kid", ParentID: "now", ProjectID: "proj_botsteam", ConversationID: a.ID}
	if r, _ := e.conversationRecap(ctx, child, ""); len(r) != 0 {
		t.Fatal("members must not receive the conversation recap")
	}
}

func TestRecapSeparatesExecutionErrorsFromDeliveries(t *testing.T) {
	e, s, _, _ := planFixture(t)
	ctx := t.Context()
	conv, err := s.CreateConversation(ctx, "proj_botsteam", "recovery")
	if err != nil {
		t.Fatal(err)
	}
	makeTask := func(id string) *core.Task {
		t.Helper()
		task := &core.Task{ID: id, ProjectID: conv.ProjectID, ConversationID: conv.ID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: id}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	failed := makeTask("original-goal")
	const diagnostic = "Execution failed: provider quota"
	if err := s.FinalizeTask(ctx, failed.ID, "", core.TaskFailed, core.RunFailed, diagnostic, "quota", nil); err != nil {
		t.Fatal(err)
	}
	partial := makeTask("partial")
	if err := s.FinalizeTaskWithReply(ctx, partial.ID, "", core.TaskFailed, core.RunSettled, "missing check", "", nil, "saved reply"); err != nil {
		t.Fatal(err)
	}
	next := makeTask("continue")
	brief, err := e.conversationRecap(ctx, next, "")
	if err != nil || len(brief) != 2 || brief[0].Outcome != "" || brief[0].Status != core.TaskFailed || brief[1].Outcome != "missing check" {
		t.Fatal(brief, err)
	}
	portable, err := e.acpChatRecap(ctx, next)
	if err != nil || strings.Contains(portable, "quota") || !strings.Contains(portable, `"request":"original-goal"`) || !strings.Contains(portable, `"final_reply":"saved reply"`) {
		t.Fatal(portable, err)
	}
	if original, err := s.GetTask(ctx, failed.ID); err != nil || original.ResultSummary != diagnostic {
		t.Fatal("execution record changed", err)
	}
}

func TestStopConversationLeavesOtherConversationsRunning(t *testing.T) {
	e, s, _, _ := planFixture(t)
	ctx := context.Background()
	a, _ := s.CreateConversation(ctx, "proj_botsteam", "A")
	b, _ := s.CreateConversation(ctx, "proj_botsteam", "B")
	jobs := map[string]*job{}
	for id, conv := range map[string]string{"in-a": a.ID, "in-b": b.ID} {
		task := &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: id, ConversationID: conv}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		task, _ = s.GetTask(ctx, id)
		e.mu.Lock()
		jobs[id] = e.newJobLocked(ctx, task)
		e.mu.Unlock()
	}
	defer func() {
		e.mu.Lock()
		for id, j := range jobs {
			delete(e.jobs, id)
			j.cancel()
		}
		e.mu.Unlock()
	}()
	_, stopped, err := e.beginStop(ctx, "proj_botsteam", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if jobs["in-a"].ctx.Err() == nil || jobs["in-b"].ctx.Err() != nil {
		t.Fatal("stop must cancel only the selected conversation")
	}
	for _, task := range stopped {
		if task.ConversationID != a.ID {
			t.Fatal("stop collected another conversation's task", task.ID)
		}
	}
	e.mu.Lock()
	otherFenced, ownFenced := e.fencedLocked("proj_botsteam", b.ID), e.fencedLocked("proj_botsteam", a.ID)
	e.mu.Unlock()
	if otherFenced || !ownFenced {
		t.Fatal("fence must block only the stopping conversation")
	}
	e.endStop(stopKey("proj_botsteam", a.ID))
}

func TestRecallOmitsOwnIdentityAndSavesBytes(t *testing.T) {
	run := &core.Task{ID: "task_123456789abc", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend_senior"}
	mems := []core.MemoryEntry{}
	for i := 0; i < 5; i++ {
		mems = append(mems, core.MemoryEntry{ID: fmt.Sprintf("mem_%d", i), Revision: 1, Scope: core.ScopeEmployee, ProjectID: run.ProjectID, EmployeeID: run.AssignedEmployeeID, Kind: "lesson", Title: "t", Content: "c", Verification: core.VerificationRecorded, Source: "bot", SourceTaskID: "task_earlier"})
	}
	full, _ := budgetMemories(mems, knowledgeBudget, nil)
	compact, refs := budgetMemories(mems, knowledgeBudget, run)
	a, _ := json.Marshal(full)
	b, _ := json.Marshal(compact)
	if len(refs) != 5 || len(b) >= len(a) || strings.Contains(string(b), run.ProjectID) || strings.Contains(string(b), run.AssignedEmployeeID) || !strings.Contains(string(b), "task_earlier") || !strings.Contains(string(b), "bot_recorded_unverified") {
		t.Fatalf("compact recall must drop only own IDs and keep provenance/trust: %s", b)
	}
	t.Logf("5 recalled entries: %d -> %d bytes", len(a), len(b))
}

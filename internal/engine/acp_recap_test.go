package engine

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestACPRecoveryKeepsFinalChoicesBeyondStoredSummary(t *testing.T) {
	e, s, _, _ := planFixture(t)
	ctx := context.Background()
	conv, err := s.CreateConversation(ctx, "proj_botsteam", "cleanup")
	if err != nil {
		t.Fatal(err)
	}
	makeTurn := func(id string) *core.Task {
		t.Helper()
		task := &core.Task{ID: id, ProjectID: conv.ProjectID, ConversationID: conv.ID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "检查"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		task, err := s.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	prev := makeTurn("first")
	const choice = "选择：只清理测试缓存。"
	const head = "保留 Docker。"
	reply := head + strings.Repeat("明细", 2500) + choice
	if err := s.FinalizeTaskWithReply(ctx, prev.ID, "", core.TaskCompleted, core.RunSettled, "短摘要", "", nil, reply); err != nil {
		t.Fatal(err)
	}
	current := makeTurn("next")
	got, err := e.acpChatRecap(ctx, current)
	if err != nil || !strings.Contains(got, head) || !strings.Contains(got, choice) || strings.Contains(got, reply) || strings.ContainsRune(got, utf8.RuneError) || len(got) > 9000 {
		t.Fatalf("recovery dropped choices or exceeded budget: %d bytes, %v", len(got), err)
	}
	current.ParentID = prev.ID
	if got, err := e.acpChatRecap(ctx, current); err != nil || got != "" {
		t.Fatalf("child task got main chat context: %d bytes, %v", len(got), err)
	}
}

func TestACPRecoveryReadbackPrivacyAndResume(t *testing.T) {
	e, p, _, prev, next := handoverFixture(t)
	ctx := context.Background()
	const current = "preserve current request"
	for _, tc := range []struct {
		resumed bool
		window  int
		want    bool
	}{{true, 128000, false}, {false, 8192, false}, {false, 0, true}} {
		plan := sessionPlan{marker: sessionMarker{ACPSessionID: "native"}}
		prompt := promptPayload{full: current}
		effective := &piruntime.EffectiveSettings{ProviderID: core.ACPProviderID, SessionID: "native", ACPResumed: tc.resumed, ContextWindow: tc.window}
		if err := e.restoreACPRoot(ctx, next, &plan, &prompt, effective, ""); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(prompt.full, current) || strings.Contains(prompt.full, "confirmed choice") != tc.want || strings.Contains(prompt.full, "short summary") {
			t.Fatal(tc, prompt.full)
		}
	}
	if _, err := e.store.RecordEvent(ctx, prev.ID, "run_before", "task_failed", `{"captured_reply":"not a final"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.RecordEvent(ctx, prev.ID, "run_before", "text_delta", "stream fragment"); err != nil {
		t.Fatal(err)
	}
	got, err := e.acpChatRecap(ctx, next)
	if err != nil || !strings.Contains(got, `"summary":"short summary"`) || strings.Contains(got, "final_reply") || strings.Contains(got, "stream fragment") || strings.Contains(got, "not a final") {
		t.Fatal(got, err)
	}
	if _, err = e.store.SetProjectMemoryPolicy(ctx, p.ID, store.MemoryOff, 0); err != nil {
		t.Fatal(err)
	}
	if got, err = e.acpChatRecap(ctx, next); err != nil || got != "" {
		t.Fatal(got, err)
	}
}

func TestHandoffVerifiedGoalOutsideTail(t *testing.T) {
	e, p, emp, prev, next := handoverFixture(t)
	ctx := context.Background()
	for i := 0; i < 16; i++ {
		if err := e.store.FinalizeTask(ctx, next.ID, "", core.TaskCompleted, core.RunSettled, "settled", "", nil); err != nil {
			t.Fatal(err)
		}
		next = &core.Task{ID: core.NewID("task"), ProjectID: p.ID, ConversationID: prev.ConversationID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "follow-up"}
		if err := e.store.CreateTask(ctx, next); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.acpChatRecap(ctx, next)
	if err != nil || !strings.Contains(got, "4 turns omitted") || !strings.Contains(got, prev.Title) || strings.Count(got, `"task_id"`) != 13 {
		t.Fatal(got, err)
	}
}

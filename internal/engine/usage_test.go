package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestTurnUsageFinalSamplingWithoutContextOccupancy(t *testing.T) {
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "usage", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitTask(t, s, task.ID); got.Status != core.TaskCompleted {
		t.Fatal(got.Status)
	}
	var usage *core.TurnUsage
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		usage, err = e.GetTurnUsage(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if usage.Ready {
			break
		}
	}
	if usage == nil || !usage.Ready || !usage.Complete || usage.Tokens == nil || usage.Tokens.Total != 123 || usage.KnownRuns != 1 {
		t.Fatalf("final run without occupancy: %+v", usage)
	}
}

func TestTurnUsageWaitsForJobsAndMarksUncertainBaselines(t *testing.T) {
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	task := &core.Task{ID: "turn-usage", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "usage", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "usage-run", TaskID: task.ID, EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	e.baselines.Store("usage-run", piruntime.TokenCounts{Input: 100, Output: 10, CacheRead: 1000})
	stats := &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 130, Output: 15, CacheRead: 1200, CacheWrite: 2}}
	e.emitRunUsage(ctx, task.ID, "usage-run", stats, false)
	e.emitRunUsage(ctx, task.ID, "usage-run", stats, true)
	if err := s.FinishRun(ctx, "usage-run", core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.jobs[task.ID] = &job{}
	e.mu.Unlock()
	u, err := e.GetTurnUsage(ctx, task.ID)
	e.mu.Lock()
	delete(e.jobs, task.ID)
	e.mu.Unlock()
	if err != nil || u.Ready || u.Tokens != nil || len(u.Bots) > 0 {
		t.Fatalf("live cleanup leaked totals: %+v %v", u, err)
	}
	u, err = e.GetTurnUsage(ctx, task.ID)
	if err != nil || !u.Complete || u.Tokens == nil || *u.Tokens != (core.TokenUsage{Input: 30, Output: 5, CacheRead: 200, CacheWrite: 2, Total: 237}) {
		t.Fatalf("continued session was overcounted: %+v %v", u, err)
	}
	// A reset cumulative counter cannot be clamped to zero and called exact.
	e.emitRunUsage(ctx, task.ID, "usage-run", &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 1}}, true)
	u, err = e.GetTurnUsage(ctx, task.ID)
	if err != nil || u.Complete || u.Tokens != nil || u.MissingRuns != 1 {
		t.Fatalf("reset baseline counted: %+v %v", u, err)
	}
	rows, _ := s.ListEvents(ctx, task.ID, 0, 100)
	var last map[string]any
	for _, ev := range rows {
		if ev.Type == "context_usage" {
			json.Unmarshal([]byte(ev.Payload), &last)
		}
	}
	if last["usage_scope"] != "unknown" {
		t.Fatal(last)
	}
}

func TestConversationUsageFencesRoundsWithLiveJobs(t *testing.T) {
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	task := &core.Task{ID: "conversation-usage", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "usage", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "conversation-run", TaskID: task.ID, EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	e.emitRunUsage(ctx, task.ID, "conversation-run", &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 4, Output: 3, CacheRead: 20, CacheWrite: 1}}, true)
	if err := s.FinishRun(ctx, "conversation-run", core.RunAborted, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.jobs[task.ID] = &job{}
	e.mu.Unlock()
	u, err := e.GetConversationUsage(ctx, task.ID)
	e.mu.Lock()
	delete(e.jobs, task.ID)
	e.mu.Unlock()
	if err != nil || u.Rounds != 1 || u.LiveRounds != 1 || u.CountedRounds != 0 || u.Tokens != nil || u.Complete || u.Turns[0].Tokens != nil {
		t.Fatalf("live cleanup leaked a conversation total: %+v %v", u, err)
	}
	// Once the job is gone, the stopped round counts with its real usage.
	u, err = e.GetConversationUsage(ctx, task.ID)
	if err != nil || !u.Complete || u.LiveRounds != 0 || u.CountedRounds != 1 || u.Tokens == nil || u.Tokens.Total != 28 || u.Turns[0].Status != core.TaskCancelled {
		t.Fatalf("stopped round missing from the conversation: %+v %v", u, err)
	}
}

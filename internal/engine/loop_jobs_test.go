package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestLoopJobsRestartDoesNotReplayInFlightIteration(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	p, _ := s.GetProject(ctx, "proj_botsteam")
	job := &core.LoopJob{ProjectID: p.ID, Goal: "fixture", Criteria: "check", EmployeeID: "bot_frontend", RunMode: core.ModeDirect, Mode: "count", MaxRuns: 12, Status: "active", NextRunAt: time.Now().Add(-time.Minute), RootPath: p.RootPath}
	if err = s.CreateLoopJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: core.NewID("task")}
	if err = s.StartLoopIteration(ctx, job, task, time.Now()); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(s, Options{PiPath: "/nonexistent/never-start", CleanupTimeout: time.Second})
	defer eng.Close(ctx)
	if err = eng.DispatchLoops(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	latest, err := s.GetLoopJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Status != "paused" || latest.Runs != 1 || latest.CurrentTaskID != "" {
		t.Fatalf("restarted Loop automatically replayed: %+v", latest)
	}
	tasks, _ := s.ListTasksByProject(ctx, p.ID)
	if len(tasks) != 1 || tasks[0].Status != core.TaskInterrupted {
		t.Fatalf("recovered tasks=%+v", tasks)
	}
}

func TestLoopJobIdempotencyStopAndTargetFence(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	eng := NewEngine(s, Options{PiPath: "/nonexistent/never-start"})
	defer eng.Close(ctx)
	req := CreateLoopJobRequest{RequestID: "12345678-1234-1234-1234-123456789abc", ProjectID: "proj_botsteam", Goal: "Watch fixture", Criteria: "Fresh check", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 60}
	first, err := eng.CreateLoopJob(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := eng.CreateLoopJob(ctx, req)
	if err != nil || second.ID != first.ID || second.ConversationID != first.ConversationID {
		t.Fatalf("duplicate plan: %+v err=%v", second, err)
	}
	req.Goal = "changed"
	if _, err = eng.CreateLoopJob(ctx, req); !errors.Is(err, store.ErrLoopConflict) {
		t.Fatalf("reused request ID overwrote goal: %v", err)
	}
	if err = eng.DeleteHistory(ctx, first.ProjectID, first.ConversationID); !errors.Is(err, store.ErrHistoryBusy) {
		t.Fatalf("deleted idle active Loop: %v", err)
	}
	if _, err = eng.StopConversation(ctx, first.ProjectID, first.ConversationID); err != nil {
		t.Fatal(err)
	}
	paused, _ := s.GetLoopJob(ctx, first.ID)
	if paused.Status != "paused" {
		t.Fatalf("conversation stop left timer active: %+v", paused)
	}
	resumed, err := eng.SetLoopJobActive(ctx, paused.ID, paused.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(ctx, first.ProjectID)
	p.RootPath = filepath.Join(t.TempDir(), "changed")
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = eng.DispatchLoops(ctx, resumed.NextRunAt); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.GetLoopJob(ctx, first.ID)
	if latest.Status != "paused" || latest.Runs != 0 {
		t.Fatalf("silently retargeted Loop: %+v", latest)
	}
}

func TestScheduledIterationStatusIsNotWholeScheduleCompletion(t *testing.T) {
	task := &core.Task{Loop: &core.LoopConfig{JobID: "loop", MaxRounds: 1, Iteration: 7}}
	for _, status := range []string{"COMPLETE", "CONTINUE"} {
		if failure, done := loopOutcome(task, status, 1, 1, 0); failure != "" || !done {
			t.Fatalf("single iteration %s failed: %s", status, failure)
		}
	}
	for _, status := range []string{"BLOCKED", ""} {
		if failure, done := loopOutcome(task, status, 1, 1, 0); failure == "" || !done {
			t.Fatalf("unsafe status %s continued", status)
		}
	}
	if round, limit := loopProgress(task, 1, 1, 0); round != 7 || limit != 0 {
		t.Fatalf("display=%d/%d", round, limit)
	}
	task.Loop.Workflow = &core.Workflow{ID: "wf"}
	if failure, _ := loopOutcome(task, "COMPLETE", 1, 1, 0); failure == "" {
		t.Fatal("workflow-less completion accepted")
	}
}

func TestLoopScheduleWaitsForContextMaintenance(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/never-start"})
	defer e.Close(ctx)
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "fixture", Criteria: "fixture", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.compactions = map[string]*chatCompaction{"fixture": {task: &core.Task{ProjectID: job.ProjectID, ConversationID: job.ConversationID, Channel: core.ChannelProject}}}
	e.mu.Unlock()
	if err = e.DispatchLoops(ctx, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.GetLoopJob(ctx, job.ID)
	e.mu.Lock()
	delete(e.compactions, "fixture")
	e.mu.Unlock()
	if latest.Runs != 0 || latest.Status != "active" {
		t.Fatalf("maintenance consumed an iteration: %+v", latest)
	}
}

func TestLoopUsageLimitCountsSettledIterationsOnly(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	settle := func(maxTokens int64, status core.TaskStatus, outcome, usage string, runs int) *core.LoopJob {
		t.Helper()
		p, _ := s.GetProject(ctx, "proj_botsteam")
		job := &core.LoopJob{ProjectID: p.ID, Goal: "fixture", EmployeeID: "bot_frontend", RunMode: core.ModeDirect, Mode: "count", MaxRuns: runs, MaxTokens: maxTokens, Status: "active", NextRunAt: time.Now().Add(-time.Minute), RootPath: p.RootPath}
		if err := s.CreateLoopJob(ctx, job); err != nil {
			t.Fatal(err)
		}
		task := &core.Task{ID: core.NewID("task")}
		if err := s.StartLoopIteration(ctx, job, task, time.Now()); err != nil {
			t.Fatal(err)
		}
		run := &core.Run{ID: core.NewID("run"), TaskID: task.ID, EmployeeID: "bot_frontend", ModelID: "m", Status: core.RunStarting}
		if err := s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		for kind, payload := range map[string]string{"context_usage": usage, "loop_outcome": outcome} {
			if _, err := s.RecordEvent(ctx, task.ID, run.ID, kind, payload); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.FinishRun(ctx, run.ID, core.RunSettled, 0, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateTaskStatus(ctx, task.ID, status); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := e.settleLoopIterationLocked(ctx, job, time.Now()); err != nil {
			t.Fatal(err)
		}
		job, err := s.GetLoopJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	const used = `{"usage_scope":"run","usage_final":true,"tokens":{"input":10,"output":20,"cacheRead":30,"cacheWrite":40}}`
	for _, c := range []struct {
		name       string
		max, spent int64
		status     core.TaskStatus
		outcome    string
		usage      string
		runs       int
		want, note string
	}{
		{"below", 101, 100, core.TaskCompleted, "CONTINUE", used, 3, "active", ""},
		{"reached", 100, 100, core.TaskCompleted, "CONTINUE", used, 3, "paused", loopUsageLimitReached},
		{"no limit", 0, 0, core.TaskCompleted, "CONTINUE", used, 3, "active", ""},
		{"unreported", 1, 0, core.TaskCompleted, "CONTINUE", `{}`, 3, "active", ""},
		{"last run", 1, 100, core.TaskCompleted, "CONTINUE", used, 1, "exhausted", ""},
	} {
		job := settle(c.max, c.status, c.outcome, c.usage, c.runs)
		if job.Status != c.want || job.TokensUsed != c.spent || job.LastError != c.note {
			t.Errorf("%s: status=%s used=%d error=%q", c.name, job.Status, job.TokensUsed, job.LastError)
		}
	}
	// A blocked iteration keeps its own reason; its tokens still count.
	job := settle(1, core.TaskCompleted, "BLOCKED", used, 3)
	if job.Status != "paused" || job.LastError == loopUsageLimitReached || job.TokensUsed != 100 {
		t.Fatalf("blocked: %+v", job)
	}
	if job, err := e.SetLoopJobActive(ctx, job.ID, job.Revision, true); err != nil || job.TokensUsed != 0 {
		t.Fatalf("resume after the limit: %+v %v", job, err)
	}
	// Resuming before the limit keeps what was already used.
	job = settle(500, core.TaskCompleted, "BLOCKED", used, 3)
	if job, err := e.SetLoopJobActive(ctx, job.ID, job.Revision, true); err != nil || job.TokensUsed != 100 {
		t.Fatalf("resume below the limit: %+v %v", job, err)
	}
	req := CreateLoopJobRequest{RequestID: "12345678-1234-1234-1234-123456789abd", ProjectID: "proj_botsteam", Goal: "g", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 60, MaxTokens: 5}
	if _, err := e.CreateLoopJob(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.MaxTokens = 6
	if _, err := e.CreateLoopJob(ctx, req); !errors.Is(err, store.ErrLoopConflict) {
		t.Fatalf("replay with another limit: %v", err)
	}
	req.RequestID, req.MaxTokens = "", -1
	if _, err := e.CreateLoopJob(ctx, req); err == nil {
		t.Fatal("negative limit accepted")
	}
}

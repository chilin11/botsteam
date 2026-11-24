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

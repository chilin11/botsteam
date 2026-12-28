package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestLoopResetAfterFallback(t *testing.T) {
	ctx := context.Background()
	e, s, _, trace := fallbackFixture(t, "*", "Your AI credits balance is too low to continue. Resets in 1s.")
	e.opts.LoopResetLimit = time.Second
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeDirect, Title: "reset", Description: "do fixture work", Loop: &core.LoopConfig{Criteria: "done", MaxRounds: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitTask(t, s, task.ID); got.Status != core.TaskFailed {
		t.Fatal(got.Status)
	}
	runs := trace()
	if len(runs) != 3 || runs[0].Model != "offline-model" || runs[1].Model != "gpt-backup" || runs[2].Model != "gpt-backup" {
		t.Fatalf("unexpected attempts: %+v", runs)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	waits := 0
	var reset loopResetWait
	for _, ev := range events {
		switch ev.Type {
		case "loop_reset_wait":
			waits++
			if json.Unmarshal([]byte(ev.Payload), &reset) != nil || reset.Code != "quota" || reset.ResetSeconds != 1 || reset.ResumeAt.IsZero() {
				t.Fatal(ev.Payload)
			}
		case "run_starting":
			if waits > 0 && ev.CreatedAt.Before(reset.ResumeAt) {
				t.Fatal("started before reset")
			}
		}
	}
	if waits != 1 {
		t.Fatal(waits)
	}
}

func TestLoopResetInterruptReleasesLane(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e, s, _, trace := fallbackFixture(t, "*", "429 rate limit. Resets in 5m.")
	wake, stop := s.SubscribeEventWake("proj_botsteam")
	defer stop()
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeDirect, Title: "reset", Description: "do fixture work", Loop: &core.LoopConfig{Criteria: "done", MaxRounds: 3}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		e.TaskView(task)
		if task.Phase == "waiting_quota_reset" {
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	e.mu.Lock()
	busy := len(e.activeRuns) != 0 || len(e.roots) != 0 || len(e.sem) != 0
	e.mu.Unlock()
	if busy {
		t.Fatal("waiting loop retained a lane or process")
	}
	got, err := e.InterruptTask(ctx, task.ID, InterruptRequest{ExpectedRunID: task.RunID})
	if err != nil || got.Status != core.TaskCancelled || len(trace()) != 2 {
		t.Fatal(got, err)
	}
}

func TestLoopResetScheduleAndGuards(t *testing.T) {
	e, s := simpleLoopEngine(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, tc := range []struct {
		code    string
		seconds int
	}{{"quota", 0}, {"quota", -1}, {"rate_limit", 21601}, {"network", 20}} {
		if e.loopReset(tc.code, tc.seconds, now) != nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Goal: "once", Mode: "count", MaxRuns: 2})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		task := &core.Task{ID: core.NewID("task")}
		now = job.NextRunAt
		if err = s.StartLoopIteration(ctx, job, task, now); err != nil {
			t.Fatal(err)
		}
		if err = s.UpdateTaskStatus(ctx, task.ID, core.TaskFailed); err != nil {
			t.Fatal(err)
		}
		if _, err = s.RecordEvent(ctx, task.ID, "", "loop_outcome", "rate_limit:90"); err != nil {
			t.Fatal(err)
		}
		if err = e.settleLoopIterationLocked(ctx, job, now); err != nil {
			t.Fatal(err)
		}
		job, err = s.GetLoopJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if delay := job.NextRunAt.Sub(now); delay < 91*time.Second || delay > 95*time.Second || job.Status != "active" || job.CurrentTaskID != "" || !strings.Contains(job.LastError, "rate_limit") {
				t.Fatal(job)
			}
		} else if job.Status != "paused" || !job.NextRunAt.IsZero() {
			t.Fatal(job)
		}
	}
	plan := &core.LoopJob{Status: "active", Mode: "interval", IntervalSeconds: 60, CreatedAt: now}
	failed := &core.Task{Status: core.TaskFailed}
	if !e.scheduleLoopReset(plan, failed, "quota:70", now) || !plan.NextRunAt.Equal(now.Add(2*time.Minute)) {
		t.Fatal(plan)
	}
	for _, stop := range []string{"paused", "cancelled", "dispatch", "tokens", "end", "unknown"} {
		j, tick := *plan, *failed
		outcome := "quota:70"
		switch stop {
		case "paused":
			j.Status = "paused"
		case "cancelled":
			tick.Status = core.TaskCancelled
		case "dispatch":
			tick.Control = &core.TaskControl{DispatchPaused: true}
		case "tokens":
			j.MaxTokens, j.TokensUsed = 5, 5
		case "end":
			j.EndsAt = &j.NextRunAt
		case "unknown":
			outcome = "INVALID"
		}
		if e.scheduleLoopReset(&j, &tick, outcome, now) {
			t.Fatal(stop)
		}
	}
}

func TestScheduledLoopLimitPersistsAndCanBeStopped(t *testing.T) {
	e, s, emp, trace := fallbackFixture(t, "*", "429 rate limit. Resets in 5m.")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Goal: "once", Mode: "count", MaxRuns: 2})
	if err != nil {
		t.Fatal(err)
	}
	for job.LastTaskID == "" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
		job, err = s.GetLoopJob(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if job.Status != "active" || job.Runs != 1 || job.LastOutcome != "rate_limit" || time.Until(job.NextRunAt) < 4*time.Minute || len(trace()) != 2 {
		t.Fatalf("plan=%+v attempts=%d", job, len(trace()))
	}
	paused, err := e.SetLoopJobActive(ctx, job.ID, job.Revision, false)
	if err != nil || paused.Status != "paused" || !paused.NextRunAt.IsZero() {
		t.Fatal(paused, err)
	}
	if err = e.DispatchLoops(ctx, job.NextRunAt.Add(time.Minute)); err != nil || len(trace()) != 2 {
		t.Fatal("paused plan fired", err)
	}
}

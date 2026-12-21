package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestPerformanceAttemptLifecycle(t *testing.T) {
	e, s := offlineEngine(t, nil)
	cleaned := make(chan string, 2)
	e.opts.OnRunCleanup = func(id string) { cleaned <- id }
	task, err := e.SubmitTask(t.Context(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "private prompt", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, s, task.ID); result.Status != core.TaskCompleted {
		t.Fatal(result.Status)
	}
	var samples []RunPerformance
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		samples, _ = e.PerformanceSnapshot()
		if len(samples) > 0 {
			break
		}
	}
	if len(samples) != 1 || len(cleaned) != 1 {
		t.Fatalf("samples=%v cleanup=%d", samples, len(cleaned))
	}
	run, err := s.GetLatestRunByTask(t.Context(), task.ID)
	if err != nil || run == nil || <-cleaned != run.ID || e.eventFence(run.ID) != nil {
		t.Fatal("cleanup/fence", err)
	}
	got := samples[0]
	raw, _ := json.Marshal(got)
	t.Log(string(raw))
	if got.Outcome != "success" || got.Runtime != "pi" || got.Location != "local" || got.Attempt != "first" {
		t.Fatal(got)
	}
	for _, key := range []string{"submit_to_slot_ms", "slot_to_ready_ms", "ready_to_send_start_ms", "ready_to_sent_ms", "sent_to_ack_ms", "sent_to_first_text_ms", "first_text_to_commit_ms", "process_stop_ms", "drain_ms", "persist_ms", "submit_to_terminal_ms"} {
		if v := got.Milliseconds[key]; v == nil || *v < 0 {
			t.Errorf("missing %s", key)
		}
	}
}

func TestPerformanceYieldResumeCancellation(t *testing.T) {
	e := &Engine{}
	j := &job{submittedAt: time.Now(), admitted: &core.Employee{}}
	for i := 0; i < 3; i++ {
		a := newAttemptClock(j, i != 0)
		a.slot = j.submittedAt.Add(time.Duration(i+1) * time.Second)
		if i < 2 {
			e.performance.record(a, errYield, false)
			continue
		}
		a.runtime(&core.Employee{ProviderID: core.ACPProviderID})
		a.sample.Location = "ssh"
		a.settled(core.TaskCancelled, a.slot, a.slot.Add(time.Second), nil)
		e.performance.record(a, nil, true)
	}
	samples, _ := e.PerformanceSnapshot()
	if len(samples) != 3 || samples[0].Outcome != "yield" || samples[1].Attempt != "resume" || samples[1].Milliseconds["submit_to_terminal_ms"] != nil || samples[2].Outcome != "cancelled" || samples[2].Runtime != "acp" || *samples[2].Milliseconds["submit_to_terminal_ms"] != 4000 || samples[2].Milliseconds["submit_to_slot_ms"] != nil {
		t.Fatal(samples)
	}
	for _, s := range samples {
		if s.Milliseconds["sent_to_first_text_ms"] != nil {
			t.Fatal("fabricated first text")
		}
	}
	for i := 0; i < 257; i++ {
		a := newAttemptClock(j, false)
		a.settled(core.TaskCompleted, j.submittedAt, a.slot, errors.New("commit failed"))
		e.performance.record(a, errRemoteQuarantined, false)
	}
	samples, _ = e.PerformanceSnapshot()
	if len(samples) != 256 || samples[0].Outcome != "quarantined" || samples[0].Milliseconds["persist_ms"] != nil {
		t.Fatal("window or quarantine")
	}
}

func TestPerformanceJobNotifications(t *testing.T) {
	e := &Engine{jobs: map[string]*job{}}
	e.mu.Lock()
	wake, cancel := e.watchTasksLocked("parent", "dependency")
	e.notifyTaskLocked("unrelated")
	if len(wake) != 0 {
		t.Fatal("unrelated wake")
	}
	j := e.newJobLocked(t.Context(), &core.Task{ID: "child", ParentID: "parent"})
	e.mu.Unlock()
	defer j.cancel()
	if cap(j.steerWake) != 1 || len(wake) != 1 || j.submittedAt.IsZero() {
		t.Fatal("admission")
	}
	cancel()
	if len(e.taskWaiters) != 0 {
		t.Fatal("leaked waiter")
	}
}

func TestPerformanceCancelledBeforeStartup(t *testing.T) {
	entered := make(chan struct{})
	e, _ := offlineEngine(t, func(ctx context.Context, _ *core.Task, _ *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
		close(entered)
		<-ctx.Done()
		return RunSetup{}, ctx.Err()
	})
	task, err := e.SubmitTask(t.Context(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "cancel", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("prepare not entered")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err = e.CancelTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	samples, _ := e.PerformanceSnapshot()
	if len(samples) != 1 || samples[0].Outcome != "cancelled" || samples[0].Milliseconds["submit_to_terminal_ms"] == nil {
		t.Fatal(samples)
	}
	for _, key := range []string{"slot_to_ready_ms", "process_stop_ms", "drain_ms", "ready_to_sent_ms", "sent_to_first_text_ms"} {
		if samples[0].Milliseconds[key] != nil {
			t.Fatal(key)
		}
	}
}

func TestPerformanceHostFenceFailure(t *testing.T) {
	e := &Engine{}
	failure := errors.New("flush failed")
	f := &runEventFence{flush: func(context.Context) error { return failure }}
	e.runFences.Store("run", f)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.emit(t.Context(), "task", "run", "question_pending", "{}"); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

package engine

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestEventBatchFirstSegmentsAndHostBarriers(t *testing.T) {
	e, s := offlineEngine(t, nil)
	const id = "test-run"
	f := &runEventFence{clock: &attemptClock{}}
	e.runFences.Store(id, f)
	defer e.runFences.Delete(id)
	b := e.newEventBatch("test-task", id)
	events := make(chan core.Event, 40)
	e.SubscribeEvents(events)
	defer e.UnsubscribeEvents(events)
	now := time.Now()
	add := func(kind, text string) { b.add(kind, text, now, true) }
	add("thinking_delta", "reason")
	if len(events) != 1 || !f.clock.committed.IsZero() {
		t.Fatal("first reasoning not committed independently")
	}
	add("thinking_delta", "second")
	add("text_delta", "preview")
	if len(events) != 3 || f.clock.committed.IsZero() {
		t.Fatal("first text waited for timer")
	}
	for _, kind := range []string{"permission_pending", "question_pending", "tool_execution_start", "auto_retry_start", "loop_round"} {
		add("text_delta", "before-"+kind)
		e.mu.Lock()
		err := e.RecordHostEvent(t.Context(), "test-task", id, kind, "{}")
		e.mu.Unlock()
		if err != nil {
			t.Fatal(kind, err)
		}
	}
	for range store.MaxDeltaRows {
		add("text_delta", strings.Repeat("x", 4096))
	}
	add("text_delta", strings.Repeat("y", store.MaxDeltaBytes+1))
	if err := b.close(); err != nil || f.flush != nil {
		t.Fatal(err)
	}
	saved, err := s.ListEvents(t.Context(), "test-task", 0, 40)
	if err != nil || len(saved) != 22 || len(events) != len(saved) {
		t.Fatal(len(saved), len(events), err)
	}
	for i, row := range saved {
		ev := <-events
		if ev.ID != row.ID || row.Payload != ev.Payload || row.Type != ev.Type || i > 0 && saved[i-1].ID >= row.ID {
			t.Fatal(i, row.ID, ev.ID)
		}
		if i >= 4 && i <= 12 && i%2 == 0 && saved[i-1].Payload != "before-"+row.Type {
			t.Fatal("barrier overtook delta", row)
		}
	}
	_, samples := e.PerformanceSnapshot()
	if len(samples) < 2 || samples[0].Rows != 1 || samples[1].Rows != 2 {
		t.Fatal("missing batch timing", samples)
	}
	for _, sample := range samples {
		if sample.Failed || sample.Rows > store.MaxDeltaRows {
			t.Fatal(sample)
		}
	}
}

func TestEventBatchFailureDrainsWithoutReplay(t *testing.T) {
	e, s := offlineEngine(t, nil)
	db, err := sql.Open("sqlite3", filepath.Join(filepath.Dir(e.opts.AgentDir), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER reject_delta BEFORE INSERT ON events WHEN NEW.type='text_delta' BEGIN SELECT RAISE(ABORT,'rejected delta'); END`); err != nil {
		t.Fatal(err)
	}
	f := &runEventFence{clock: &attemptClock{}}
	e.runFences.Store("run", f)
	defer e.runFences.Delete("run")
	b := e.newEventBatch("test", "run")
	b.add("thinking_delta", "first", time.Now(), true)
	b.add("thinking_delta", "must rollback", time.Now(), true)
	b.add("text_delta", "rejected", time.Now(), true)
	if err := b.close(); err == nil || !f.clock.committed.IsZero() {
		t.Fatal("failed batch treated as committed")
	}
	if got, err := s.ListEvents(t.Context(), "test", 0, 10); err != nil || len(got) != 1 || got[0].Payload != "first" {
		t.Fatal(got, err)
	}
	_, samples := e.PerformanceSnapshot()
	if len(samples) != 2 || samples[1].Rows != 2 || !samples[1].Failed {
		t.Fatal(samples)
	}
	task, err := e.SubmitTask(t.Context(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "fail closed", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitTask(t, s, task.ID)
	if got.Status != core.TaskFailed || !strings.Contains(got.ResultSummary, "rejected delta") {
		t.Fatal("lost stream not propagated", got.Status, got.ResultSummary)
	}
	// Close must not race the failing job's final removal and drain its expected error again.
	e.mu.Lock()
	j := e.jobs[task.ID]
	e.mu.Unlock()
	if j != nil {
		select {
		case <-j.done:
		case <-time.After(3 * time.Second):
			t.Fatal("failed job did not drain")
		}
	}
	run, err := s.GetLatestRunByTask(t.Context(), task.ID)
	if err != nil || run == nil || run.Status != core.RunFailed {
		t.Fatal("unexpected durable run state", err, run)
	}
}

func TestEventBatchTimerAndRunIsolation(t *testing.T) {
	e, s := offlineEngine(t, nil)
	a, b := &runEventFence{clock: &attemptClock{}}, &runEventFence{clock: &attemptClock{}}
	e.runFences.Store("a", a)
	e.runFences.Store("b", b)
	defer e.runFences.Delete("a")
	defer e.runFences.Delete("b")
	first := e.newEventBatch("task-a", "a")
	defer first.close()
	second := e.newEventBatch("task-b", "b")
	defer second.close()
	events := make(chan core.Event, 10)
	e.SubscribeEvents(events)
	defer e.UnsubscribeEvents(events)
	for _, batch := range []*eventBatch{first, second} {
		batch.add("text_delta", "first", time.Now(), true)
		<-events
	}
	first.add("text_delta", strings.Repeat("x", 4096), time.Now(), true)
	select {
	case row := <-events:
		if row.RunID != "a" || len(row.Payload) != 4096 {
			t.Fatal(row.ID, row.RunID)
		}
	case <-time.After(time.Second):
		t.Fatal("ready batch stranded")
	}
	second.add("text_delta", "idle", time.Now(), false)
	select {
	case row := <-events:
		if row.RunID != "b" || row.Payload != "idle" {
			t.Fatal(row)
		}
	case <-time.After(time.Second):
		t.Fatal("idle flush stranded")
	}
	for _, id := range []string{"a", "b"} {
		rows, err := s.ListEvents(t.Context(), "task-"+id, 0, 10)
		if err != nil || len(rows) != 2 || rows[1].RunID != id {
			t.Fatal(id, len(rows), err)
		}
	}
}

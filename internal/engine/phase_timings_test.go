package engine

import (
	"context"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestPhaseTimingUnionAndAttempts(t *testing.T) {
	at := func(ms int) time.Time { return time.UnixMilli(int64(ms)) }
	sample := &store.PhaseSample{Dependency: 20 * time.Millisecond, Slot: 30 * time.Millisecond, Warm: 40 * time.Millisecond, Complete: true, Prompts: []store.PromptSpan{{Run: "a", Start: at(100), End: at(300)}, {Run: "b", Start: at(500), End: at(900)}}}
	r := store.PhaseRecord{ID: "worker", Sample: sample}
	ev := func(run, id, kind string, ms int) {
		r.Events = append(r.Events, core.Event{RunID: run, Type: kind, CreatedAt: at(ms), Payload: `{"id":"` + id + `","created_at":"1999-01-01"}`})
	}
	ev("a", "1", "permission_pending", 50)
	ev("a", "2", "question_pending", 125)
	ev("a", "1", "permission_allowed", 150)
	ev("a", "2", "question_answered", 200)
	ev("b", "1", "permission_pending", 550)
	ev("b", "1", "permission_denied", 750)
	m := summarizePhase(r, at(900))
	if !m.Complete || *m.Execution != 300 || *m.User != 350 || *m.Dependency != 20 || *m.Warm != 40 || *m.Slot != 30 {
		t.Fatal(m)
	}
	ev("b", "lost", "question_pending", 800)
	m = summarizePhase(r, at(5000))
	if m.Complete || *m.Execution != 200 || *m.User != 450 {
		t.Fatal(m)
	}
	if m = summarizePhase(store.PhaseRecord{}, at(10)); m.Complete || m.Execution != nil || m.User != nil {
		t.Fatal("invented missing observations")
	}
}
func TestPhaseClockBlockingOnly(t *testing.T) {
	c := &phaseClock{}
	c.begin("dependency", "")
	start := c.start
	c.begin("dependency", "")
	if c.start != start {
		t.Fatal("duplicate wake restarted clock")
	}
	if c.snapshot(start.Add(8*time.Millisecond)).Dependency != 8*time.Millisecond {
		t.Fatal("active snapshot")
	}
	c.end()
	p := newPrefixStagger()
	p.cap = 15 * time.Millisecond
	ctx := context.Background()
	_, release, err := p.enter(ctx, "first", "prefix", time.Minute, c)
	if err != nil || c.sample.Warm != 0 {
		t.Fatal(err)
	}
	defer release()
	_, done, err := p.enter(ctx, "second", "prefix", time.Minute, c)
	if err != nil || c.sample.Warm < 15*time.Millisecond {
		t.Fatal(c.sample.Warm, err)
	}
	done()
}

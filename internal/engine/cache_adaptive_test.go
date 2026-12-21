package engine

import (
	"context"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"botsteam/internal/core"
)

func TestCacheWindowTimesFirstWriteNotMessageEnd(t *testing.T) {
	now := time.Now()
	c := newCacheWindows("")
	warm := parseCacheObservation(`{"call":1,"settled":true,"stop_reason":"stop","tokens":{"cacheRead":1024}}`)
	c.expect("ok", "key", now)
	c.sent("ok", now.Add(time.Minute))
	c.sent("ok", now.Add(9*time.Minute))
	observed := now.Add(time.Hour)
	c.observe("ok", warm, observed)
	if got := c.samples["key"]; len(got) != 1 || got[0].GapMS != 60000 || !got[0].At.Equal(observed) {
		t.Fatalf("generation or second write affected gap: %+v", got)
	}
	for _, id := range []string{"missing", "zero", "negative", "compacted", "unknown"} {
		c.expect(id, id, now)
		switch id {
		case "zero":
			c.sent(id, now)
		case "negative":
			c.sent(id, now.Add(-time.Minute))
		case "compacted":
			c.forget(id)
			c.sent(id, observed)
		case "unknown":
			c.sent(id, observed)
			c.observe(id, cacheObservation{Call: 1}, observed)
		}
		c.observe(id, warm, observed)
		if len(c.samples[id]) != 0 {
			t.Fatalf("invalid sample: %s", id)
		}
	}
	if len(c.probes) != 0 {
		t.Fatal("first-call probes not consumed")
	}
}

func TestPrefixAdaptiveColdStreakAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPrefixStagger()
		cold := parseCacheObservation(`{"call":1,"settled":true,"tools_sha256":"A","tokens":{"input":4000,"cacheWrite":96,"cacheRead":0}}`)
		warm := parseCacheObservation(`{"call":1,"settled":true,"tools_sha256":"A","tokens":{"cacheRead":1024}}`)
		enter := func(id string, clock *phaseClock) func() {
			_, release, err := p.enter(t.Context(), id, "key", cacheWindowDefault, clock)
			if err != nil {
				t.Fatal(err)
			}
			return release
		}
		checkWait := func(want time.Duration) {
			t.Helper()
			defer enter("first", nil)()
			clock := &phaseClock{}
			start := time.Now()
			defer enter("next", clock)()
			if elapsed := time.Since(start); elapsed != want || clock.sample.Warm != want {
				t.Fatalf("wait=%v phase=%v want %v", elapsed, clock.sample.Warm, want)
			}
		}
		wave := func(o cacheObservation) {
			t.Helper()
			defer enter("leader", nil)()
			go func() { time.Sleep(time.Millisecond); p.observeFirst("leader", cold) }()
			defer enter("sibling", nil)()
			later := cold
			later.Call = 2
			p.observeFirst("sibling", later)
			p.observeFirst("sibling", o)
			p.observeFirst("sibling", cold)
		}
		checkWait(8 * time.Second)
		wave(cold)
		for _, payload := range []string{
			`{"call":1,"settled":true,"tokens":{"input":5000}}`,
			`{"call":1,"settled":true,"tokens":{"input":5000,"cacheRead":null}}`,
			`{"call":1,"settled":true,"tokens":{"input":4095,"cacheRead":0}}`,
			`{"call":1,"settled":true,"tokens":{"input":5000,"cacheRead":1}}`,
			`{"call":1,"settled":false,"stop_reason":"aborted","tokens":{"input":5000,"cacheRead":0}}`,
			`{"call":1,"settled":false,"stop_reason":"error","tokens":{"input":5000,"cacheRead":0}}`,
		} {
			unknown := parseCacheObservation(payload)
			unknown.Tools = "A"
			wave(unknown)
			if p.evidence["key"].cold != 1 {
				t.Fatalf("unknown usage changed streak: %s", payload)
			}
		}
		checkWait(8 * time.Second)
		wave(cold)
		checkWait(2 * time.Second)
		wave(cold)
		checkWait(0)
		time.Sleep(prefixEvidenceTTL)
		checkWait(8 * time.Second)
		wave(cold)
		wave(cold)
		checkWait(2 * time.Second)
		other := cold
		other.Tools = "B"
		wave(other)
		checkWait(8 * time.Second)
		wave(cold)
		wave(cold)
		wave(cold)
		checkWait(0)
		release := enter("recovery", nil)
		p.observeFirst("recovery", warm)
		release()
		if got := p.evidence["key"]; got.cold != 0 || got.at.IsZero() {
			t.Fatalf("warm did not clear cold streak: %+v", got)
		}
		checkWait(0)
		time.Sleep(cacheWindowDefault)
		checkWait(8 * time.Second)
		if len(p.runs) != 0 || len(p.inFlight) != 0 {
			t.Fatal("flight leaked")
		}
	})
}

func TestPrefixAdaptiveScopeAndBound(t *testing.T) {
	task := core.Task{ParentID: "root", ProjectID: "project", ConversationID: "chat"}
	emp := core.Employee{ID: "bot", ProviderID: "provider", ModelID: "model"}
	key := func(task core.Task, emp core.Employee) string {
		return prefixStaggerKey(&task, &emp, "system", "rules", false)
	}
	base := key(task, emp)
	if base == "" {
		t.Fatal("missing shared key")
	}
	for _, field := range []string{"root", "project", "chat", "bot", "provider", "model", "readonly", "review"} {
		a, b := task, emp
		switch field {
		case "root":
			a.ParentID += "2"
		case "project":
			a.ProjectID += "2"
		case "chat":
			a.ConversationID += "2"
		case "bot":
			b.ID += "2"
		case "provider":
			b.ProviderID += "2"
		case "model":
			b.ModelID += "2"
		case "readonly":
			a.ReadOnly = true
		case "review":
			a.Kind = core.TaskKindReview
		}
		if key(a, b) == base {
			t.Fatalf("scope collision: %s", field)
		}
	}
	if prefixStaggerKey(&task, &emp, "system", "rules", true) == base || prefixStaggerKey(&task, &emp, "changed", "rules", false) == base || prefixStaggerKey(&task, &emp, "system", "changed", false) == base {
		t.Fatal("remote, system or rules collision")
	}
	if key(core.Task{ProjectID: "project"}, emp) != "" || prefixStaggerKey(&task, &emp, "", "rules", false) != "" {
		t.Fatal("missing prefix or root chat entered stagger")
	}
	emp.ProviderID = core.ACPProviderID
	if key(task, emp) != "" {
		t.Fatal("ACP entered stagger")
	}
	p := newPrefixStagger()
	for i := 0; i < prefixEvidenceLimit+10; i++ {
		id := strconv.Itoa(i)
		_, release, err := p.enter(t.Context(), id, id, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		p.observeFirst(id, parseCacheObservation(`{"call":1,"settled":true,"tokens":{"cacheRead":2048}}`))
		release()
	}
	if len(p.evidence) != prefixEvidenceLimit {
		t.Fatalf("evidence size %d", len(p.evidence))
	}
}

func TestSchedulerPrefixBypassOnlyQueuedInteractive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSlotScheduler(1)
		if !s.tryAcquire("busy", slotInteractive) {
			t.Fatal("slot")
		}
		defer s.release("busy", slotInteractive)
		e := &Engine{slots: s, prefixStagger: newPrefixStagger()}
		task := &core.Task{ParentID: "root", ProjectID: "project"}
		emp := &core.Employee{ID: "bot"}
		for _, class := range []slotClass{slotWorker, slotLoop, slotInteractive} {
			ctx, cancel := context.WithCancel(t.Context())
			go func() { _ = s.acquire(ctx, "queued", class, nil) }()
			synctest.Wait()
			if s.interactiveQueued() != (class == slotInteractive) {
				t.Fatalf("queue class %d", class)
			}
			release, err := e.waitPrefixWarm(t.Context(), task, emp, "system", "rules", false, "run")
			if err != nil {
				t.Fatal(err)
			}
			if (len(e.prefixStagger.runs) == 0) != (class == slotInteractive) {
				t.Fatalf("wrong bypass for class %d", class)
			}
			release()
			cancel()
			synctest.Wait()
			if s.interactiveQueued() {
				t.Fatal("cancelled waiter still counted")
			}
		}
	})
}

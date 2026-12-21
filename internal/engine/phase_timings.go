package engine

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A task-wide sample cannot separate a native attempt's approval events. Drop
// the mixed sample rather than writing partial Pi data as whole-task timing.
func (e *Engine) selectPhaseClock(j *job, model *core.Employee) {
	if j.timings != nil && model.IsACPEmployee() {
		e.mu.Lock()
		j.timings = nil
		e.mu.Unlock()
	}
}

type phaseClock struct {
	mu     sync.Mutex
	sample store.PhaseSample
	start  time.Time
	kind   string
}

func (c *phaseClock) begin(kind, run string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kind != "" {
		return
	}
	c.start = time.Now()
	c.kind = kind
	if kind == "prompt" {
		c.sample.Prompts = append(c.sample.Prompts, store.PromptSpan{Run: run, Start: c.start})
	}
}
func (c *phaseClock) add(s *store.PhaseSample, now time.Time) {
	d := now.Sub(c.start)
	if d < 0 {
		return
	}
	switch c.kind {
	case "dependency":
		s.Dependency += d
	case "slot":
		s.Slot += d
	case "warm":
		s.Warm += d
	case "prompt":
		s.Prompts[len(s.Prompts)-1].End = c.start.Add(d)
	}
}
func (c *phaseClock) end() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.add(&c.sample, time.Now())
	c.kind = ""
}
func (c *phaseClock) snapshot(now time.Time) store.PhaseSample {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sample
	s.Prompts = append([]store.PromptSpan(nil), s.Prompts...)
	c.add(&s, now)
	return s
}

type MemberTiming struct {
	ID         string `json:"task_id"`
	Dependency *int64 `json:"dependency_wait_ms"`
	Slot       *int64 `json:"slot_wait_ms"`
	Warm       *int64 `json:"cache_warm_wait_ms"`
	Execution  *int64 `json:"execution_ms"`
	User       *int64 `json:"user_wait_ms"`
	Complete   bool   `json:"complete"`
}

func (e *Engine) PhaseTimings(ctx context.Context, root string, now time.Time) ([]MemberTiming, error) {
	rows, err := e.store.ReadPhases(ctx, root)
	if err != nil {
		return nil, err
	}
	out := []MemberTiming{}
	for _, r := range rows {
		if r.Sample == nil {
			e.mu.Lock()
			var clock *phaseClock
			if j := e.jobs[r.ID]; j != nil {
				clock = j.timings
			}
			e.mu.Unlock()
			if clock != nil {
				s := clock.snapshot(now)
				r.Sample = &s
			}
		}
		out = append(out, summarizePhase(r, now))
	}
	return out, nil
}
func summarizePhase(r store.PhaseRecord, now time.Time) MemberTiming {
	t := MemberTiming{ID: r.ID}
	s := r.Sample
	if s == nil {
		return t
	}
	t.Complete = s.Complete
	t.Dependency = new(s.Dependency.Milliseconds())
	t.Slot = new(s.Slot.Milliseconds())
	t.Warm = new(s.Warm.Milliseconds())
	pending := map[string]store.PromptSpan{}
	var waits []store.PromptSpan
	for _, ev := range r.Events {
		var v struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(ev.Payload), &v) != nil || v.ID == "" || ev.RunID == "" {
			t.Complete = false
			continue
		}
		kind, state, _ := strings.Cut(ev.Type, "_")
		key := kind + ":" + ev.RunID + ":" + v.ID
		span, ok := pending[key]
		if state == "pending" {
			if !ok {
				pending[key] = store.PromptSpan{Run: ev.RunID, Start: ev.CreatedAt}
			}
			continue
		}
		if !ok || ev.CreatedAt.Before(span.Start) {
			t.Complete = false
			continue
		}
		delete(pending, key)
		span.End = ev.CreatedAt
		waits = append(waits, span)
	}
	for _, span := range pending {
		t.Complete = false
		span.End = now
		for _, p := range s.Prompts {
			if p.Run == span.Run && p.End.Before(span.End) {
				span.End = p.End
			}
		}
		if span.End.After(span.Start) {
			waits = append(waits, span)
		}
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i].Start.Before(waits[j].Start) })
	var merged []store.PromptSpan
	for _, w := range waits {
		n := len(merged)
		if n == 0 || merged[n-1].Run != w.Run || merged[n-1].End.Before(w.Start) {
			merged = append(merged, w)
		} else if w.End.After(merged[n-1].End) {
			merged[n-1].End = w.End
		}
	}
	var user, execution time.Duration
	for _, w := range merged {
		user += w.End.Sub(w.Start)
	}
	for _, p := range s.Prompts {
		execution += p.End.Sub(p.Start)
		for _, w := range merged {
			if w.Run != p.Run {
				continue
			}
			start, end := p.Start, p.End
			if w.Start.After(start) {
				start = w.Start
			}
			if w.End.Before(end) {
				end = w.End
			}
			execution -= max(0, end.Sub(start))
		}
	}
	t.Execution = new(max(0, execution.Milliseconds()))
	t.User = new(user.Milliseconds())
	return t
}

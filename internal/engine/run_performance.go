package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Samples never carry task, project, model, Run or session identifiers.
type RunPerformance struct {
	Location, Runtime, Attempt, Outcome string
	Milliseconds                        map[string]*float64
	QueueHighWater, QueueFull           int
	QueueBlocked                        time.Duration
}

type performanceWindow struct {
	mu          sync.Mutex
	samples     [256]RunPerformance
	count, next int
	writes      store.EventWriteWindow
}

func (e *Engine) PerformanceSnapshot() ([]RunPerformance, []store.EventWriteTiming) {
	w := &e.performance
	w.mu.Lock()
	samples := append([]RunPerformance(nil), w.samples[:w.count]...)
	w.mu.Unlock()
	return samples, w.writes.Snapshot()
}

type attemptClock struct {
	sample                                RunPerformance
	submitted, slot, ready, ack, terminal time.Time
	wireMu                                sync.Mutex
	start, sent, text, committed          time.Time
}

func newAttemptClock(j *job, resumed bool) *attemptClock {
	a := &attemptClock{submitted: j.submittedAt, sample: RunPerformance{Location: "unknown", Runtime: "unknown", Attempt: "first", Milliseconds: map[string]*float64{}}}
	if resumed {
		a.sample.Attempt = "resume"
	}
	if j.admitted != nil {
		a.runtime(j.admitted)
	}
	return a
}
func (a *attemptClock) runtime(emp *core.Employee) {
	a.sample.Runtime = "pi"
	if emp.IsACPEmployee() {
		a.sample.Runtime = "acp"
	}
}
func (a *attemptClock) observer() *piruntime.RunObserver {
	stamp := func(dst *time.Time) func(time.Time) {
		return func(t time.Time) {
			a.wireMu.Lock()
			if dst.IsZero() {
				*dst = t
			}
			a.wireMu.Unlock()
		}
	}
	return &piruntime.RunObserver{WriteStart: stamp(&a.start), WriteComplete: stamp(&a.sent), Ack: stamp(&a.ack), FirstText: stamp(&a.text), Queue: func(depth int, full bool, blocked time.Duration) {
		a.wireMu.Lock()
		defer a.wireMu.Unlock()
		a.sample.QueueHighWater = max(a.sample.QueueHighWater, depth)
		if full {
			a.sample.QueueFull++
			a.sample.QueueBlocked += blocked
		}
	}}
}
func (a *attemptClock) span(name string, start, end time.Time) {
	if !start.IsZero() && !end.IsZero() && !end.Before(start) {
		a.sample.Milliseconds[name] = new(float64(end.Sub(start)) / float64(time.Millisecond))
	} else {
		a.sample.Milliseconds[name] = nil
	}
}
func (a *attemptClock) settled(status core.TaskStatus, started, done time.Time, err error) {
	if err != nil {
		return
	}
	a.span("persist_ms", started, done)
	if !store.Terminal(status) {
		return
	}
	a.terminal = done
	switch status {
	case core.TaskCompleted:
		a.sample.Outcome = "success"
	case core.TaskCancelled:
		a.sample.Outcome = "cancelled"
	default:
		a.sample.Outcome = "failed"
	}
}
func (w *performanceWindow) record(a *attemptClock, result error, cancelled bool) {
	if a == nil {
		return
	}
	a.wireMu.Lock()
	defer a.wireMu.Unlock()
	if a.sample.Outcome == "" {
		switch {
		case errors.Is(result, errRemoteQuarantined):
			a.sample.Outcome = "quarantined"
		case cancelled:
			a.sample.Outcome = "cancelled"
		case errors.Is(result, errYield):
			a.sample.Outcome = "yield"
		case errors.Is(result, errPiHistoryLost), errors.Is(result, errModelFallback), errors.Is(result, errACPRotation):
			a.sample.Outcome = "retry"
		default:
			a.sample.Outcome = "failed"
		}
	}
	if a.sample.Attempt == "first" {
		a.span("submit_to_slot_ms", a.submitted, a.slot)
	}
	a.span("slot_to_ready_ms", a.slot, a.ready)
	a.span("ready_to_send_start_ms", a.ready, a.start)
	a.span("ready_to_sent_ms", a.ready, a.sent)
	a.span("sent_to_ack_ms", a.sent, a.ack)
	a.span("sent_to_first_text_ms", a.sent, a.text)
	a.span("first_text_to_commit_ms", a.text, a.committed)
	a.span("submit_to_terminal_ms", a.submitted, a.terminal)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples[w.next] = a.sample
	w.count = min(w.count+1, len(w.samples))
	w.next = (w.next + 1) % len(w.samples)
}

// The pump owns no lock needed by a fence holder. A batch flush registered
// under mu may only persist/publish, never call emit or acquire Engine.mu.
type runEventFence struct {
	dispatch           *dispatchReads
	mu                 sync.Mutex
	flush              func(context.Context) error
	clock              *attemptClock
	firstTextAttempted bool
}

func (e *Engine) eventFence(runID string) *runEventFence {
	if runID == "" {
		return nil
	}
	v, _ := e.runFences.Load(runID)
	f, _ := v.(*runEventFence)
	return f
}
func (f *runEventFence) textCommitted(payload string, err error) {
	if f.firstTextAttempted || strings.TrimSpace(payload) == "" {
		return
	}
	f.firstTextAttempted = true
	if err == nil {
		f.clock.wireMu.Lock()
		f.clock.committed = time.Now()
		f.clock.wireMu.Unlock()
	}
}

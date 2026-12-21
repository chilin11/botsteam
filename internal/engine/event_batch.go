package engine

import (
	"context"
	"strings"
	"time"

	"botsteam/internal/store"
)

// The pump and host barriers share only the Run fence. No callback under this
// lock waits for the pump, acquires Engine.mu, or calls emit recursively.
type eventBatch struct {
	e                      *Engine
	fence                  *runEventFence
	taskID, runID          string
	pending                strings.Builder
	kind                   string
	at, started            time.Time
	deadline               *time.Timer
	short                  bool
	rows                   []store.Delta
	bytes                  int
	seenText, seenThinking bool
	failure                error
}

func (e *Engine) newEventBatch(taskID, runID string) *eventBatch {
	f := e.eventFence(runID)
	if f == nil {
		f = &runEventFence{clock: &attemptClock{}}
	}
	b := &eventBatch{e: e, fence: f, taskID: taskID, runID: runID}
	f.mu.Lock()
	f.flush = func(context.Context) error { return b.flushLocked() }
	f.mu.Unlock()
	return b
}

func (b *eventBatch) sealLocked() {
	if b.pending.Len() == 0 {
		return
	}
	b.rows = append(b.rows, store.Delta{Type: b.kind, Payload: b.pending.String(), CreatedAt: b.at})
	b.pending.Reset()
}

func (b *eventBatch) flushLocked() error {
	b.sealLocked()
	if len(b.rows) == 0 {
		return nil
	}
	rows := b.rows
	b.rows = nil
	b.bytes = 0
	if b.deadline != nil {
		b.deadline.Stop()
		b.deadline = nil
	}
	b.started = time.Time{}
	// The caller may be a cancelled approval request. Its lifetime must never
	// discard reliable output, nor may an uncertain transaction be retried.
	ctx, cancel := b.e.cleanupContext()
	defer cancel()
	events, err := b.e.store.RecordDeltaBatch(b.e.performance.writes.Context(ctx), b.taskID, b.runID, rows)
	if err != nil && b.failure == nil {
		b.failure = err
	}
	for _, d := range rows {
		if d.Type == "text_delta" {
			b.fence.textCommitted(d.Payload, err)
		}
	}
	for i := range events {
		b.e.publishCommittedEvent(&events[i])
	}
	return err
}

func (b *eventBatch) flush() error {
	b.fence.mu.Lock()
	defer b.fence.mu.Unlock()
	b.flushLocked()
	return b.failure
}
func (b *eventBatch) close() error {
	b.fence.mu.Lock()
	defer b.fence.mu.Unlock()
	b.flushLocked()
	b.fence.flush = nil
	return b.failure
}

// Preserve the original 4 KiB/32 ms coalescing. Once a segment is ready,
// only take more records if they are already queued; never sleep for a batch.
func (b *eventBatch) add(kind, text string, at time.Time, backlog bool) {
	if text == "" {
		return
	}
	b.fence.mu.Lock()
	defer b.fence.mu.Unlock()
	first := false
	switch kind {
	case "thinking_delta":
		first = !b.seenThinking
		b.seenThinking = true
	case "text_delta":
		if !b.seenText && strings.TrimSpace(text) != "" {
			first = true
			b.seenText = true
		}
	}
	if b.bytes+len(text) > store.MaxDeltaBytes || (!b.started.IsZero() && time.Since(b.started) >= 32*time.Millisecond) {
		b.flushLocked()
	}
	if kind != b.kind {
		b.sealLocked()
	}
	if b.pending.Len() == 0 {
		b.kind = kind
		b.at = at
	}
	if b.started.IsZero() {
		b.started = time.Now()
	}
	b.pending.WriteString(text)
	b.bytes += len(text)
	if b.pending.Len() >= 4096 {
		b.sealLocked()
	}
	count := len(b.rows)
	if b.pending.Len() > 0 {
		count++
	}
	if first || b.bytes >= store.MaxDeltaBytes || count >= store.MaxDeltaRows || (len(b.rows) > 0 && !backlog) {
		b.flushLocked()
		return
	}
	// A queued record may be large to decode or carry no delta at all.
	// Keep the original segment deadline even when a ready row shortens it.
	if b.deadline == nil || len(b.rows) > 0 && !b.short {
		if b.deadline != nil {
			b.deadline.Stop()
		}
		wait := 32*time.Millisecond - time.Since(b.started)
		b.short = len(b.rows) > 0
		if b.short {
			wait = min(wait, 4*time.Millisecond)
		}
		var timer *time.Timer
		timer = time.AfterFunc(wait, func() {
			b.fence.mu.Lock()
			defer b.fence.mu.Unlock()
			if b.deadline == timer {
				b.flushLocked()
			}
		})
		b.deadline = timer
	}
}

package engine

import (
	"context"
	"time"

	"botsteam/internal/core"
)

func (e *Engine) SubscribeEvents(ch chan core.Event) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.subscribers[ch] = struct{}{}
}

// Caller must unsubscribe before closing its channel. The lock synchronizes sends/removal.
func (e *Engine) UnsubscribeEvents(ch chan core.Event) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	delete(e.subscribers, ch)
}

// RecordHostEvent persists and publishes trusted host lifecycle notifications.
// It grants no runtime capability; permission authority remains in the broker.
func (e *Engine) RecordHostEvent(ctx context.Context, taskID, runID, kind, payload string) error {
	if kind == "model_observation" {
		o := parseCacheObservation(payload)
		e.prefixStagger.observeFirst(runID, o)
		e.cacheWindows.observe(runID, o, time.Now())
	}
	return e.emit(ctx, taskID, runID, kind, payload)
}
func (e *Engine) emit(ctx context.Context, taskID, runID, kind, payload string) error {
	f := e.eventFence(runID)
	if f != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.flush != nil {
			if err := f.flush(ctx); err != nil {
				return err
			}
		}
	}
	ev, err := e.store.RecordEvent(e.performance.writes.Context(ctx), taskID, runID, kind, payload)
	if f != nil && kind == "text_delta" {
		f.textCommitted(payload, err)
	}
	if err != nil {
		return err
	}
	e.publishCommittedEvent(ev)
	return nil
}

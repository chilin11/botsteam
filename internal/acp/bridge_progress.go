package acp

import (
	"context"
	"errors"
	"time"

	"botsteam/internal/piruntime"
)

const defaultProgressTimeout = 5 * time.Minute

var errNoProgress = errors.New(piruntime.ACPNoProgress)

// One clock spans the initial prompt and all its steers. Neither metering
// nor a local or native delivery receipt is evidence of model progress.
// Antigravity ACP does not emit incremental tool_call updates while the model
// streams large tool-call arguments (e.g., multi-file write_file payloads), so
// the default window must accommodate multi-minute silent generation.
func (b *bridge) watchProgress(ctx context.Context, cancel context.CancelCauseFunc) {
	limit := b.m.root().progressTimeout
	if limit <= 0 {
		limit = defaultProgressTimeout
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		b.mu.Lock()
		if b.turnCtx != ctx || !b.active || ctx.Err() != nil {
			b.mu.Unlock()
			return
		}
		wait := b.progressWaitLocked(limit)
		if wait <= 0 {
			cancel(errNoProgress)
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		timer.Reset(wait)
	}
}

func (b *bridge) progressWaitLocked(limit time.Duration) time.Duration {
	if b.asking {
		return limit
	}
	for _, tool := range b.tools {
		if !tool.ended && tool.reported == nil && !tool.superseded {
			return limit
		}
	}
	return limit - time.Since(b.lastProgress)
}

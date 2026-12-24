package acp

import (
	"context"
	"errors"
	"time"

	"botsteam/internal/piruntime"
)

var errNoProgress = errors.New(piruntime.ACPNoProgress)

// One clock spans the initial prompt and all its steers. Neither metering
// nor a local or native delivery receipt is evidence of model progress.
func (b *bridge) watchProgress(ctx context.Context, cancel context.CancelCauseFunc) {
	limit := b.m.root().progressTimeout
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

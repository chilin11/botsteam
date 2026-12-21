package engine

import (
	"context"
	"sync"
)

// Reuse the scheduler's project stop fence without cancelling any work. The
// callback holds Engine.mu only while admitting the lease, not during Git I/O.
func (e *Engine) AcquireRestoreFence(ctx context.Context, ids []string) (func(), error) {
	err := e.WithProjectRelinkFence(ctx, ids[0], "", ids[1:], func() error {
		for _, id := range ids {
			e.stopping[id] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, id := range ids {
			delete(e.stopping, id)
		}
		e.signalLocked()
	}), nil
}

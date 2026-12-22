package engine

import (
	"context"
	"sync"
)

// Roots track reservations for cleanup; they are not exclusive locks.
// File operations retain their own authorization and ownership checks.
type rootLease struct {
	count int
}

// Different conversations can share a workspace subject to the global run
// limit, with priority and per-project fairness enforced by slotScheduler.
// Same-conversation ordering is enforced separately.
func (e *Engine) acquireLane(ctx context.Context, root string, onSlotWait func()) (func(), error) {
	return e.acquireLaneClass(ctx, root, "", slotInteractive, onSlotWait)
}

func (e *Engine) acquireLaneClass(ctx context.Context, root, projectID string, class slotClass, onSlotWait func()) (func(), error) {
	e.mu.Lock()
	sched := e.schedulerLocked()
	if l := e.roots[root]; l != nil {
		l.count++
	} else {
		e.roots[root] = &rootLease{count: 1}
	}
	e.mu.Unlock()
	releaseRoot := func() {
		e.mu.Lock()
		if l := e.roots[root]; l != nil {
			if l.count--; l.count <= 0 {
				delete(e.roots, root)
			}
		}
		e.signalLocked()
		e.mu.Unlock()
	}
	if err := sched.acquire(ctx, projectID, class, onSlotWait); err != nil {
		releaseRoot()
		return nil, err
	}
	if e.sem != nil {
		e.sem <- struct{}{}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if e.sem != nil {
				<-e.sem
			}
			sched.release(projectID, class)
			releaseRoot()
		})
	}, nil
}

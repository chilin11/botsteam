package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"botsteam/internal/core"
)

// acquire reserves a workspace run slot without a queue-phase callback.
func (e *Engine) acquire(ctx context.Context, root string) (func(), error) {
	return e.acquireLane(ctx, root, nil)
}

func TestWorkspaceReservationsAllowIndependentRuns(t *testing.T) {
	for _, root := range []string{t.TempDir(), "remote:fixture-authority"} {
		t.Run(root, func(t *testing.T) {
			e := &Engine{sem: make(chan struct{}, 3), roots: map[string]*rootLease{}, changed: make(chan struct{})}
			first, err := e.acquireLane(context.Background(), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			second, err := e.acquireLane(context.Background(), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			third, err := e.acquire(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			if e.roots[root].count != 3 || len(e.sem) != 3 {
				t.Fatal("same workspace did not admit three runs")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			waited := false
			_, err = e.acquireLane(ctx, root, func() { waited = true })
			if !errors.Is(err, context.DeadlineExceeded) || !waited {
				t.Fatalf("slot limit not enforced: %v", err)
			}
			if e.roots[root].count != 3 {
				t.Fatal("cancelled waiter leaked reservation")
			}
			second()
			if e.roots[root].count != 2 {
				t.Fatal("release removed other reservations")
			}
			first()
			third()
			if len(e.roots) != 0 || len(e.sem) != 0 {
				t.Fatal("reservations leaked")
			}
		})
	}
}

// After a restart, an SSH run in an unknown state holds a run slot the scheduler
// does not count. Waiting for it must stay stoppable, and a due Loop must not
// wait at all: it asks while holding the engine lock.
func TestSlotHeldOutsideTheSchedulerNeverBlocksStopOrTheEngine(t *testing.T) {
	root := t.TempDir()
	e := &Engine{sem: make(chan struct{}, 1), roots: map[string]*rootLease{}, changed: make(chan struct{})}
	e.sem <- struct{}{}
	within := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(what + " blocked")
		}
	}
	within("a stopped task", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		waited := false
		if _, err := e.acquireLane(ctx, root, func() { waited = true }); !errors.Is(err, context.DeadlineExceeded) || !waited {
			t.Errorf("err=%v waited=%v", err, waited)
		}
	})
	within("a due Loop", func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if admission, err := e.reserveLoopLaneLocked(&core.Project{RootPath: root}); admission != nil || err != nil {
			t.Errorf("admission=%v err=%v", admission, err)
		}
	})
	if len(e.roots) != 0 || e.slots.stats().Active != 0 {
		t.Fatalf("reservations leaked: roots=%d %+v", len(e.roots), e.slots.stats())
	}
	<-e.sem
	release, err := e.acquire(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

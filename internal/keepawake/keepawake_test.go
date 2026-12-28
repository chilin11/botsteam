package keepawake

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunHoldsOnlyWhileWorking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var working, fail atomic.Bool
		var held, starts atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, time.Second, working.Load, func() (func(), error) {
				starts.Add(1)
				if fail.Load() {
					return nil, errors.New("unavailable")
				}
				held.Add(1)
				return func() { held.Add(-1) }, nil
			})
		}()
		step := func(isWorking bool, wantHeld, wantStarts int32) {
			t.Helper()
			working.Store(isWorking)
			time.Sleep(3 * time.Second)
			synctest.Wait()
			if held, starts := held.Load(), starts.Load(); held != wantHeld || starts != wantStarts {
				t.Fatalf("working=%v: held=%d starts=%d, want %d and %d", isWorking, held, starts, wantHeld, wantStarts)
			}
		}
		step(false, 0, 0)
		step(true, 1, 1) // one hold for the whole stretch
		step(false, 0, 1)
		fail.Store(true)
		step(true, 0, 2) // a failure is not retried on every check
		fail.Store(false)
		step(false, 0, 2)
		step(true, 1, 3)
		cancel()
		<-done
		if held.Load() != 0 {
			t.Fatal("shutdown left the computer awake")
		}
	})
}

package keepawake

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunHoldsOnlyWhileWorking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		working, fail := false, false
		held, starts := 0, 0
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, time.Second, func() bool { return working }, func() (func(), error) {
				starts++
				if fail {
					return nil, errors.New("unavailable")
				}
				held++
				return func() { held-- }, nil
			})
		}()
		step := func(isWorking bool, wantHeld, wantStarts int) {
			t.Helper()
			working = isWorking
			time.Sleep(3 * time.Second)
			synctest.Wait()
			if held != wantHeld || starts != wantStarts {
				t.Fatalf("working=%v: held=%d starts=%d, want %d and %d", isWorking, held, starts, wantHeld, wantStarts)
			}
		}
		step(false, 0, 0)
		step(true, 1, 1) // one hold for the whole stretch
		step(false, 0, 1)
		fail = true
		step(true, 0, 2) // a failure is not retried on every check
		fail = false
		step(false, 0, 2)
		step(true, 1, 3)
		cancel()
		<-done
		if held != 0 {
			t.Fatal("shutdown left the computer awake")
		}
	})
}

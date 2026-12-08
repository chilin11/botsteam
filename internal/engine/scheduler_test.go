package engine

import (
	"context"
	"testing"
	"time"
)

func TestSlotSchedulerInteractiveHeadroomPreventsWorkerStarvation(t *testing.T) {
	// With limit=4, reserve=1 so at most 3 workers run concurrently and 1 slot
	// stays immediately available for interactive user turns in any project.
	s := newSlotScheduler(4)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := s.acquire(ctx, "proj_ps5", slotWorker, nil); err != nil {
			t.Fatalf("worker %d failed: %v", i, err)
		}
	}

	// 4th worker must wait because the 4th slot is reserved for interactive turns.
	w4Done := make(chan error, 1)
	w4Waited := make(chan struct{}, 1)
	go func() {
		w4Done <- s.acquire(ctx, "proj_ps5", slotWorker, func() { w4Waited <- struct{}{} })
	}()
	select {
	case <-w4Waited:
	case <-time.After(time.Second):
		t.Fatal("4th worker did not wait for worker headroom")
	}

	// Interactive root chat in another project must acquire IMMEDIATELY with zero wait.
	interactiveWaited := false
	if err := s.acquire(ctx, "proj_botsteam", slotInteractive, func() { interactiveWaited = true }); err != nil {
		t.Fatalf("interactive turn failed: %v", err)
	}
	if interactiveWaited {
		t.Fatal("interactive turn should not wait while reserved slot is free")
	}

	// Releasing interactive slot does not admit w4 while workerActive == 3.
	s.release("proj_botsteam", slotInteractive)
	select {
	case err := <-w4Done:
		t.Fatalf("w4 stole interactive reserve after interactive release: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	// Releasing a worker slot admits w4.
	s.release("proj_ps5", slotWorker)
	select {
	case err := <-w4Done:
		if err != nil {
			t.Fatalf("w4 acquire failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("w4 was not admitted after worker slot freed")
	}

	// Clean up all remaining worker slots.
	for i := 0; i < 3; i++ {
		s.release("proj_ps5", slotWorker)
	}
	if st := s.stats(); st.Active != 0 || st.WorkerActive != 0 || st.Queued != 0 {
		t.Fatalf("scheduler leaked state: %+v", st)
	}
}

func TestSlotSchedulerPriorityAndPerProjectFairness(t *testing.T) {
	// With limit=2 (reserve=0), fill both slots with proj_a workers, then queue:
	//   1) proj_a worker (already has 2 active)
	//   2) proj_b worker (has 0 active — should beat proj_a on fairness)
	//   3) proj_c interactive (highest priority — should beat all workers)
	s := newSlotScheduler(2)
	ctx := context.Background()
	if err := s.acquire(ctx, "proj_a", slotWorker, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.acquire(ctx, "proj_a", slotWorker, nil); err != nil {
		t.Fatal(err)
	}

	order := make(chan string, 3)
	queue := func(label, project string, class slotClass) {
		waited := make(chan struct{}, 1)
		go func() {
			if err := s.acquire(ctx, project, class, func() { waited <- struct{}{} }); err == nil {
				order <- label
			}
		}()
		select {
		case <-waited:
		case <-time.After(time.Second):
			t.Fatalf("%s did not enter wait queue", label)
		}
	}

	queue("a_worker", "proj_a", slotWorker)
	queue("b_worker", "proj_b", slotWorker)
	queue("c_interactive", "proj_c", slotInteractive)

	// Release 1 -> interactive must wake first.
	s.release("proj_a", slotWorker)
	if got := <-order; got != "c_interactive" {
		t.Fatalf("expected interactive first, got %s", got)
	}
	// Release 2 -> proj_b (0 active) must beat proj_a (still 0? Wait: after 2 releases proj_a has 0 active, so hold 1 proj_a active while testing!).
	// Let's release c_interactive instead so proj_a still has 1 active!
	s.release("proj_c", slotInteractive)
	if got := <-order; got != "b_worker" {
		t.Fatalf("expected fairer proj_b worker ahead of proj_a worker, got %s", got)
	}
	s.release("proj_b", slotWorker)
	if got := <-order; got != "a_worker" {
		t.Fatalf("expected proj_a worker last, got %s", got)
	}

	s.release("proj_a", slotWorker)
	s.release("proj_a", slotWorker)
	if st := s.stats(); st.Active != 0 || st.Queued != 0 {
		t.Fatalf("scheduler leaked state: %+v", st)
	}
}

func TestSlotSchedulerCancelledWaiterDoesNotLeak(t *testing.T) {
	s := newSlotScheduler(1)
	if err := s.acquire(context.Background(), "p1", slotInteractive, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.acquire(ctx, "p2", slotWorker, func() { waited <- struct{}{} })
	}()
	<-waited
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected cancellation error")
	}
	s.release("p1", slotInteractive)
	if st := s.stats(); st.Active != 0 || st.Queued != 0 {
		t.Fatalf("cancelled waiter leaked state: %+v", st)
	}
}

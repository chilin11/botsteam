package engine

import (
	"context"
	"sync"

	"botsteam/internal/core"
)

type slotClass int

const (
	// slotInteractive covers user-initiated root chats and resuming Leaders.
	// They always jump ahead of queued workers/loops and keep reserved headroom
	// when global concurrency >= 4 so another project's worker fan-out cannot
	// block an interactive chat.
	slotInteractive slotClass = iota
	// slotWorker covers delegated subtasks (ParentID != "").
	slotWorker
	// slotLoop covers background scheduled loop executions.
	slotLoop
)

type slotWaiter struct {
	seq       uint64
	projectID string
	class     slotClass
	granted   chan struct{}
	done      bool
}

type SchedulerStats struct {
	Limit              int `json:"limit"`
	Active             int `json:"active"`
	WorkerActive       int `json:"worker_active"`
	WorkerLimit        int `json:"worker_limit"`
	InteractiveReserve int `json:"interactive_reserve"`
	Queued             int `json:"queued"`
}

// slotScheduler manages concurrent run slots with:
//   - priority classes: interactive root turns > delegated workers > scheduled loops
//   - interactive headroom: reserves 1 slot when limit >= 4 (2 when limit >= 8)
//     so background fan-outs never starve interactive chats or resuming Leaders
//   - per-project fairness: within the same priority class, wakes the queued
//     waiter from the project with the fewest active slots first (FIFO tie-break)
type slotScheduler struct {
	mu            sync.Mutex
	limit         int
	active        int
	workerActive  int
	projectActive map[string]int
	waiters       []*slotWaiter
	nextSeq       uint64
}

func newSlotScheduler(limit int) *slotScheduler {
	if limit <= 0 {
		limit = 2
	}
	return &slotScheduler{
		limit:         limit,
		projectActive: map[string]int{},
	}
}

func interactiveReserveFor(limit int) int {
	switch {
	case limit >= 8:
		return 2
	case limit >= 4:
		return 1
	default:
		return 0
	}
}

func taskSlotClass(t *core.Task) slotClass {
	if t == nil {
		return slotInteractive
	}
	if t.ParentID != "" {
		return slotWorker
	}
	if t.Loop != nil && t.Loop.JobID != "" {
		return slotLoop
	}
	return slotInteractive
}

func (s *slotScheduler) canAdmitLocked(class slotClass) bool {
	if s.active >= s.limit {
		return false
	}
	if class == slotInteractive {
		return true
	}
	workerCap := s.limit - interactiveReserveFor(s.limit)
	return s.workerActive < workerCap
}

func (s *slotScheduler) admitLocked(projectID string, class slotClass) {
	s.active++
	if class != slotInteractive {
		s.workerActive++
	}
	s.projectActive[projectID]++
}

func (s *slotScheduler) tryAcquire(projectID string, class slotClass) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.canAdmitLocked(class) {
		return false
	}
	s.admitLocked(projectID, class)
	return true
}

func (s *slotScheduler) acquire(ctx context.Context, projectID string, class slotClass, onWait func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.canAdmitLocked(class) {
		s.admitLocked(projectID, class)
		s.mu.Unlock()
		return nil
	}
	s.nextSeq++
	w := &slotWaiter{
		seq:       s.nextSeq,
		projectID: projectID,
		class:     class,
		granted:   make(chan struct{}),
	}
	s.waiters = append(s.waiters, w)
	s.mu.Unlock()

	if onWait != nil {
		onWait()
	}

	select {
	case <-w.granted:
		if err := ctx.Err(); err != nil {
			s.release(projectID, class)
			return err
		}
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		if w.done {
			s.mu.Unlock()
			s.release(projectID, class)
			return ctx.Err()
		}
		w.done = true
		s.removeWaiterLocked(w)
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *slotScheduler) removeWaiterLocked(target *slotWaiter) {
	for i, w := range s.waiters {
		if w == target {
			s.waiters = append(s.waiters[:i], s.waiters[i+1:]...)
			return
		}
	}
}

func (s *slotScheduler) release(projectID string, class slotClass) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active > 0 {
		s.active--
	}
	if class != slotInteractive && s.workerActive > 0 {
		s.workerActive--
	}
	if n := s.projectActive[projectID] - 1; n <= 0 {
		delete(s.projectActive, projectID)
	} else {
		s.projectActive[projectID] = n
	}
	s.wakeNextLocked()
}

func (s *slotScheduler) wakeNextLocked() {
	for len(s.waiters) > 0 {
		bestIdx := -1
		for i, w := range s.waiters {
			if !s.canAdmitLocked(w.class) {
				continue
			}
			if bestIdx < 0 || s.preferWaiterLocked(w, s.waiters[bestIdx]) {
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			return
		}
		w := s.waiters[bestIdx]
		s.waiters = append(s.waiters[:bestIdx], s.waiters[bestIdx+1:]...)
		w.done = true
		s.admitLocked(w.projectID, w.class)
		close(w.granted)
	}
}

// preferWaiterLocked picks higher priority class first; within the same class,
// picks the project with fewer currently active slots (DRR/least-loaded fairness),
// breaking ties by FIFO arrival sequence.
func (s *slotScheduler) preferWaiterLocked(a, b *slotWaiter) bool {
	if a.class != b.class {
		return a.class < b.class
	}
	pa, pb := s.projectActive[a.projectID], s.projectActive[b.projectID]
	if pa != pb {
		return pa < pb
	}
	return a.seq < b.seq
}

func (s *slotScheduler) interactiveQueued() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.waiters {
		if w.class == slotInteractive && !w.done {
			return true
		}
	}
	return false
}

func (s *slotScheduler) stats() SchedulerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	reserve := interactiveReserveFor(s.limit)
	return SchedulerStats{
		Limit:              s.limit,
		Active:             s.active,
		WorkerActive:       s.workerActive,
		WorkerLimit:        s.limit - reserve,
		InteractiveReserve: reserve,
		Queued:             len(s.waiters),
	}
}

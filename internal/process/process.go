// Package process owns subprocess lifetimes. No caller may reap the leader or
// signal a rediscovered PID. This supervises process groups/jobs, not escaped
// setsid processes, services or arbitrary shell side effects.
package process

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

var ErrCleanupUnknown = errors.New("process cleanup not positively confirmed")

type Supervisor struct {
	cmd              *exec.Cmd
	native           nativeSupervisor
	stop             chan struct{}
	done             chan struct{}
	once             sync.Once
	probeMu          sync.Mutex
	finalizing       bool
	startedAt        time.Time
	executionEndedAt time.Time
	waitErr          error
	cleanupErr       error
}

func Start(cmd *exec.Cmd) (*Supervisor, error) { return start(cmd, false) }

// StartNested is for stdio helpers themselves inside a supervised Run. Their
// children must be killed within the outer supervisor's TERM grace period.
func StartNested(cmd *exec.Cmd) (*Supervisor, error) { return start(cmd, true) }

func start(cmd *exec.Cmd, nested bool) (*Supervisor, error) {
	s := &Supervisor{cmd: cmd, stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.native.start(cmd, &s.startedAt); err != nil {
		return nil, err
	}
	go s.monitor(nested)
	return s, nil
}
func (s *Supervisor) monitor(nested bool) {
	defer close(s.done)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		s.probeMu.Lock()
		exited, err := s.native.exited()
		if exited || err != nil {
			s.markFinalizingLocked()
		}
		s.probeMu.Unlock()
		if err != nil {
			s.cleanupErr = ErrCleanupUnknown
			break
		}
		if exited {
			break
		}
		select {
		case <-s.stop:
			goto stopping
		case <-tick.C:
		}
	}
stopping:
	s.probeMu.Lock()
	s.markFinalizingLocked()
	s.probeMu.Unlock()
	// Leader remains unreaped through the final group signal on Unix. Windows
	// created it suspended and assigned its kill-on-close Job before resuming.
	_ = s.native.terminate(nested)
	deadline := time.Now().Add(5 * time.Second)
	for {
		empty, err := s.native.empty()
		if err != nil {
			s.cleanupErr = ErrCleanupUnknown
			break
		}
		if empty {
			s.cleanupErr = nil
			break
		}
		if time.Now().After(deadline) {
			s.cleanupErr = ErrCleanupUnknown
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.waitErr = s.cmd.Wait()
	s.native.close()
}

// StillRunning probes the pinned leader, without reaping it or racing native handle closure.
func (s *Supervisor) StillRunning() bool {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.finalizing {
		return false
	}
	select {
	case <-s.stop:
		return false
	default:
	}
	exited, err := s.native.exited()
	if exited {
		s.markFinalizingLocked()
	}
	return !exited && err == nil
}

func (s *Supervisor) markFinalizingLocked() {
	if !s.finalizing {
		s.executionEndedAt = time.Now()
		s.finalizing = true
	}
}

func (s *Supervisor) StartedAt() time.Time { return s.startedAt }

// ExecutionEndedAt is when supervision first observed exit or began stop,
// excluding time spent draining and confirming cleanup.
func (s *Supervisor) ExecutionEndedAt() time.Time {
	<-s.done
	return s.executionEndedAt
}

func (s *Supervisor) RequestStop() { s.once.Do(func() { close(s.stop) }) }

func (s *Supervisor) Stop(ctx context.Context) error {
	s.RequestStop()
	select {
	case <-ctx.Done():
		return errors.Join(ErrCleanupUnknown, ctx.Err())
	case <-s.done:
		return s.cleanupErr
	}
}
func (s *Supervisor) Wait() error                       { <-s.done; return s.waitErr }
func (s *Supervisor) Done() <-chan struct{}             { return s.done }
func (s *Supervisor) CleanupError() error               { <-s.done; return s.cleanupErr }
func (s *Supervisor) Identity() (boot, creation string) { return s.native.identity() }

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
	cmd        *exec.Cmd
	native     nativeSupervisor
	stop       chan struct{}
	done       chan struct{}
	once       sync.Once
	waitErr    error
	cleanupErr error
}

func Start(cmd *exec.Cmd) (*Supervisor, error) {
	s := &Supervisor{cmd: cmd, stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.native.start(cmd); err != nil {
		return nil, err
	}
	go s.monitor()
	return s, nil
}
func (s *Supervisor) monitor() {
	defer close(s.done)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		exited, err := s.native.exited()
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
	// Leader remains unreaped through the final group signal on Unix. Windows
	// created it suspended and assigned its kill-on-close Job before resuming.
	if err := s.native.terminate(); err != nil {
		s.cleanupErr = ErrCleanupUnknown
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		empty, err := s.native.empty()
		if err != nil {
			s.cleanupErr = ErrCleanupUnknown
			break
		}
		if empty {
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
func (s *Supervisor) Stop(ctx context.Context) error {
	s.once.Do(func() { close(s.stop) })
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

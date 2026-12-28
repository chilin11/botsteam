//go:build linux || darwin

package process

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

var termGrace = 150 * time.Millisecond

type nativeSupervisor struct {
	pid            int
	boot, creation string
}

func (n *nativeSupervisor) start(cmd *exec.Cmd, startedAt *time.Time) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	*startedAt = time.Now()
	n.pid = cmd.Process.Pid
	n.boot, n.creation = processIdentity(n.pid)
	return nil
}
func (n *nativeSupervisor) terminate(nested bool) error {
	// The unreaped leader pins the PGID, so a reused unrelated group is never
	// signalled. macOS returns EPERM for a group whose members are all zombies;
	// that is only accepted when the group is verified to have no live member.
	signal := func(sig syscall.Signal) error {
		err := syscall.Kill(-n.pid, sig)
		if err == nil || errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if errors.Is(err, syscall.EPERM) {
			if empty, e := n.empty(); e == nil && empty {
				return nil
			}
		}
		return err
	}
	if nested {
		return signal(syscall.SIGKILL)
	}
	_ = signal(syscall.SIGTERM)
	deadline := time.Now().Add(termGrace)
	for {
		if empty, err := n.empty(); err == nil && empty {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		time.Sleep(min(10*time.Millisecond, remaining))
	}
	return signal(syscall.SIGKILL)
}
func (n *nativeSupervisor) close()                     {}
func (n *nativeSupervisor) identity() (string, string) { return n.boot, n.creation }

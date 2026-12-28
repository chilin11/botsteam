//go:build !linux && !darwin && !windows

package process

import (
	"errors"
	"os/exec"
	"time"
)

type nativeSupervisor struct{}

func (*nativeSupervisor) start(*exec.Cmd, *time.Time) error {
	return errors.New("ProcessSupervisor unsupported on this OS")
}
func (*nativeSupervisor) exited() (bool, error)      { return false, ErrCleanupUnknown }
func (*nativeSupervisor) terminate(bool) error       { return ErrCleanupUnknown }
func (*nativeSupervisor) empty() (bool, error)       { return false, ErrCleanupUnknown }
func (*nativeSupervisor) close()                     {}
func (*nativeSupervisor) identity() (string, string) { return "", "" }

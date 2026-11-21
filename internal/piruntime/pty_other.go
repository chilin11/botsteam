//go:build !darwin && !linux

package piruntime

import (
	"errors"
	"os"
	"os/exec"
)

// Windows needs ConPTY with an extended STARTUPINFO, which os/exec cannot
// express; subscription sign-in is reported as unsupported there for now.
const ptySupported = false

func startInPTY(*exec.Cmd) (*os.File, error) {
	return nil, errors.New("subscription sign-in is not supported on this platform yet")
}

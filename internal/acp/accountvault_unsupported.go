//go:build !darwin && !windows

package acp

import (
	"errors"
	"os/exec"
)

var errAccountVaultUnsupported = errors.New("isolated Antigravity accounts require macOS or Windows")

func openAccountVault(dir string) (home string, release func() error, err error) {
	return "", nil, errAccountVaultUnsupported
}

func removeAccountVault(dir string) error { return errAccountVaultUnsupported }

func isolateAccountCommand(cmd *exec.Cmd, home string) error { return errAccountVaultUnsupported }

func isolateUsageCommand(cmd *exec.Cmd, home, usageHome string) error {
	return errAccountVaultUnsupported
}

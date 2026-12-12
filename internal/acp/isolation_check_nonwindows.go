//go:build !windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"botsteam/internal/process"
)

type isolationControl struct{}

func pinSSHPolicy(string, string, bool, bool) (func(), error) { return nil, nil }

func (*Manager) scopeServiceEnvironment(*exec.Cmd) error { return nil }

func (*Manager) scopeSSHEnvironment(*exec.Cmd, string) error { return nil }

func (m *Manager) windowsIsolationStatus(bool) IsolationStatus { return isolationNotInstalled }
func (m *Manager) beginIsolationChange() func()                { return func() {} }
func (m *Manager) recoverDeletedAccounts()                     {}
func (m *Manager) startWindowsApproved(cmd *exec.Cmd) (*process.Supervisor, error) {
	if m.testIsolation != nil && m.testCommand != nil {
		return process.Start(cmd)
	}
	return nil, ErrIsolationUnverified
}

func (m *Manager) lockAccountRegistry() (func(), error)    { return func() {}, nil }
func (m *Manager) prepareNewAccountVault() (func(), error) { return nil, nil }

var errUnsafeAccountLog = errors.New("Antigravity sign-in identity could not be confirmed from a private account log")

func readAccountLogDir(dir string) ([]os.DirEntry, func(), error) {
	entries, err := os.ReadDir(dir)
	return entries, func() {}, err
}

func openAccountLog(dir, name string) (*os.File, error) { return os.Open(filepath.Join(dir, name)) }

func deleteAccountVaultLocked(dir string, commit func() error) error {
	if err := removeAccountVault(dir); err != nil {
		return err
	}
	return commit()
}

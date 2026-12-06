package acp

import "os/exec"

// SetTestCommand lets external tests (package acp_test) run the fake agent.
func SetTestCommand(m *Manager, fn func(args ...string) *exec.Cmd) { m.testCommand = fn }

// UseTestVault replaces DiskImages/Seatbelt with a plain private HOME per account.
func UseTestVault(m *Manager) {
	useTestVault(m)
	m.pool.removeVault = func(string) error { return nil }
}

package acp

import (
	"errors"
	"os/exec"

	"botsteam/internal/process"
)

var ErrIsolationUnverified = errors.New("isolated Antigravity accounts are paused: this agy version has not passed the Windows isolation check")

// IsolationStatus is the offline compatibility proof reported to the UI. It
// is not authorization to launch an arbitrary executable.
type IsolationStatus struct {
	IsolationState      string `json:"isolation_state"`
	IsolationReasonCode string `json:"isolation_reason_code"`
	IsolationReason     string `json:"isolation_reason"`
}

var isolationNotInstalled = IsolationStatus{IsolationState: "not_installed"}
var isolationReady = IsolationStatus{IsolationState: "ready"}
var isolationChecking = IsolationStatus{IsolationState: "checking"}
var isolationTooOld = IsolationStatus{"unverified", "runtime_too_old", "Update to Antigravity " + MinWindowsIsolationVersion + " or newer"}
var isolationIntegrity = IsolationStatus{"unverified", "image_mismatch", "The runtime differs from the installed image; reinstall Antigravity"}
var isolationArchitecture = IsolationStatus{"unverified", "architecture_mismatch", "The runtime is not a compatible Windows executable"}
var isolationUnapproved = IsolationStatus{"unverified", "build_unverified", "This build is not verified for separate accounts"}
var isolationFailed = IsolationStatus{"unverified", "check_failed", "This Antigravity build could not be verified for separate login storage"}
var isolationTimeout = IsolationStatus{"unverified", "check_timeout", "The Antigravity isolation check timed out"}

func (m *Manager) isolationStatus() IsolationStatus {
	r := m.root()
	switch r.host() {
	case "windows":
		if r.testIsolation != nil {
			return r.testIsolation()
		}
		return r.windowsIsolationStatus(false)
	case "darwin":
		if _, _, err := r.Executable(); err == nil {
			return isolationReady
		}
	}
	return isolationNotInstalled
}

// RecheckIsolation starts or joins a local, offline Windows artifact check.
// The returned snapshot describes the request even if polling later observes
// that the background check has already completed.
func (m *Manager) RecheckIsolation() (IsolationStatus, error) {
	r := m.root()
	if r.host() != "windows" {
		return IsolationStatus{}, errNoIsolatedAccounts
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.installRunning() {
		return IsolationStatus{}, ErrBusy
	}
	return r.windowsIsolationStatus(true), nil
}

func (m *Manager) installRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.install != nil && m.install.State == "running"
}

func (m *Manager) startAccountProcess(cmd *exec.Cmd) (*process.Supervisor, error) {
	return m.root().startPlatformAccountProcess(cmd, m.host() == "windows" && m.managed())
}

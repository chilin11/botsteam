package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"botsteam/internal/safefile"
)

var ErrLocalAccountConsent = errors.New("consent to using the local Antigravity account in Settings first; it may share the official IDE/CLI identity")
var errNoIsolatedAccounts = errors.New("isolated Antigravity account management is unavailable on this host")

func (m *Manager) host() string {
	if m.root().hostOS != "" {
		return m.root().hostOS
	}
	return runtime.GOOS
}
func (m *Manager) consentFile() string { return filepath.Join(m.root().dir, "local-account-consent") }
func (m *Manager) consentLocked() bool {
	if m.host() != "windows" {
		return false
	}
	path := m.consentFile()
	st, err := os.Lstat(path)
	if err != nil || st.Size() != int64(len("consented\n")) || !safefile.PrivateRegular(path, st) {
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && string(raw) == "consented\n"
}

// SetLocalAccountConsent serializes changes with account leases. Revocation
// never signs the user out of Google's shared account or alters its profile.
func (m *Manager) SetLocalAccountConsent(consent bool) error {
	r := m.root()
	if r.host() != "windows" {
		return errNoIsolatedAccounts
	}
	if !consent {
		_, resume, err := r.quiesceQuota(context.Background(), localAccount)
		if err != nil {
			return err
		}
		defer resume()
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.pool.users != 0 || r.maintenanceLocked() {
		return ErrBusy
	}
	if r.consentLocked() == consent && consent {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.dir), 0700); err != nil {
		return err
	}
	// Do not let pre-consent account data become authoritative on the first grant.
	if err := r.handleLocked(localAccount).clearQuotaLocked(); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(r.dir, "probe.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !consent {
		err := os.Remove(r.consentFile())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(r.dir, 0700); err != nil {
		return err
	}
	return safefile.WritePrivate(r.consentFile(), []byte("consented\n"))
}

// LocalAdmission checks host and account policy without mounting a vault or launching agy.
func (m *Manager) LocalAdmission() error {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if err := r.pool.blocked(); err != nil {
		return err
	}
	if r.host() != "windows" && r.host() != "darwin" {
		return errors.New("local Antigravity ACP is unavailable on this host")
	}
	l, err := r.listLocked()
	if err != nil {
		return err
	}
	if err := r.accountAdmissionLocked(l.Active); err != nil {
		return err
	}
	if r.suspension() != nil {
		return ErrSuspended
	}
	return nil
}

// accountAdmissionLocked checks the selected track without touching a credential.
func (r *Manager) accountAdmissionLocked(id string) error {
	if id == localAccount {
		if r.pool.isolatedOnly {
			return ErrNoAccount
		}
		if r.host() == "windows" && !r.consentLocked() {
			return ErrLocalAccountConsent
		}
	} else if r.host() == "windows" && r.isolationStatus() != isolationReady {
		return ErrIsolationUnverified
	}
	return nil
}

func (m *Manager) accountPolicyReady() bool {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	id := m.accountID
	if m.owner == nil {
		l, err := r.listLocked()
		if err != nil {
			return false
		}
		id = l.Active
	}
	return r.pool.blocked() == nil && r.accountAdmissionLocked(id) == nil
}

func (m *Manager) preparePrivateRuntime() error {
	root := m.privateRoot()
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	for _, p := range []string{m.profileDir(), m.tempRoot()} {
		if err := safefile.EnsurePrivateDir(p); err != nil {
			return errors.New("Antigravity requires a private profile and temporary directory")
		}
	}
	return nil
}

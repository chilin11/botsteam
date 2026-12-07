package acp

import (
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
func (m *Manager) localDefaultOnly() bool { return m.host() == "windows" }
func (m *Manager) consentFile() string    { return filepath.Join(m.root().dir, "local-account-consent") }
func (m *Manager) consentLocked() bool {
	if !m.localDefaultOnly() {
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
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if !r.localDefaultOnly() {
		return errNoIsolatedAccounts
	}
	if r.pool.users != 0 {
		return ErrBusy
	}
	if r.consentLocked() == consent && consent {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.dir), 0700); err != nil {
		return err
	}
	// Do not let a pre-consent probe become authoritative on the first grant.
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
	if r.pool.storageErr != nil {
		return r.pool.storageErr
	}
	switch r.host() {
	case "windows":
		if !r.consentLocked() {
			return ErrLocalAccountConsent
		}
	case "darwin":
		l, err := r.listLocked()
		if err != nil {
			return err
		}
		if r.pool.isolatedOnly && l.Active == localAccount {
			return ErrNoAccount
		}
	default:
		return errors.New("local Antigravity ACP is unavailable on this host")
	}
	if r.suspension() != nil {
		return ErrSuspended
	}
	return nil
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

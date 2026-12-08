package acp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/process"
	"botsteam/internal/safefile"
)

func TestWindowsBridgeUnknownCleanupKeepsLeaseUntilConfirmed(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	confirmed := false
	t.Cleanup(func() {
		if !confirmed {
			close(done)
		}
	})
	tmp, err := safefile.CreatePrivateDir(h.tempRoot(), "run-")
	if err != nil {
		release()
		t.Fatal(err)
	}
	h.cleanupAfterProcess(tmp, done, func() error { return nil }, process.ErrCleanupUnknown)
	release()
	if err := m.LocalAdmission(); !errors.Is(err, process.ErrCleanupUnknown) {
		t.Fatalf("admission while cleanup pending: %v", err)
	}
	if _, rel, err := openAccountVault(dir); !errors.Is(err, errWindowsVaultInUse) {
		if rel != nil {
			_ = rel()
		}
		t.Fatalf("second Manager could open profile while stop unknown: %v", err)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("temp path retired before cleanup confirmation: %v", err)
	}
	close(done)
	confirmed = true
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := m.LocalAdmission(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("admission remained blocked after positive cleanup")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("confirmed temp path was not retired: %v", err)
	}
}

func TestWindowsBridgeFinalUnknownCleanupStaysBlocked(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := m.SetLocalAccountConsent(true); err != nil {
		t.Fatal(err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	done, examined := make(chan struct{}), make(chan struct{})
	h.cleanupAfterProcess("", done, func() error { close(examined); return process.ErrCleanupUnknown }, process.ErrCleanupUnknown)
	release()
	close(done)
	select {
	case <-examined:
	case <-time.After(3 * time.Second):
		t.Fatal("final cleanup state was not checked")
	}
	if _, rel, err := m.leaseAccount(t.Context(), false); !errors.Is(err, process.ErrCleanupUnknown) {
		if rel != nil {
			rel()
		}
		t.Fatalf("done without positive proof should not reopen admission: %v", err)
	}
}

func TestWindowsAccountLogIdentityRejectsJunctionAndBroadDACL(t *testing.T) {
	for _, mode := range []string{"private", "directory-junction", "file-hard-link", "broad-directory", "broad-file"} {
		t.Run(mode, func(t *testing.T) {
			m, a, _ := windowsVaultFixture(t)
			if err := m.SelectAccount(a.ID); err != nil {
				t.Fatal(err)
			}
			h, release, err := m.leaseAccount(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			logDir := filepath.Join(h.profileDir(), acpAppDataDir, "log")
			actual := logDir
			if mode == "directory-junction" || mode == "file-hard-link" {
				actual = filepath.Join(t.TempDir(), "private")
			}
			if err := safefile.EnsurePrivateDir(actual); err != nil {
				t.Fatal(err)
			}
			name := "acp-server-fixture.log"
			file := filepath.Join(actual, name)
			if err := safefile.CreatePrivateFile(file, []byte("authenticated successfully as fixture@example.invalid\n")); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "directory-junction":
				windowsJunction(t, logDir, actual)
			case "file-hard-link":
				if err := safefile.EnsurePrivateDir(logDir); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(file, filepath.Join(logDir, name)); err != nil {
					t.Fatal(err)
				}
			case "broad-directory":
				makeWindowsFixtureNonPrivate(t, logDir)
			case "broad-file":
				makeWindowsFixtureNonPrivate(t, file)
			}
			got, err := h.accountFromLogs()
			if mode == "private" {
				if err != nil || got != "fixture@example.invalid" {
					t.Fatalf("valid private log: %q %v", got, err)
				}
			} else if got != "" || !errors.Is(err, errUnsafeAccountLog) {
				t.Fatalf("unsafe identity accepted: %q %v", got, err)
			}
		})
	}
}

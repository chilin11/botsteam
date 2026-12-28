package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestConcurrentACPRunsShareOnlyTheAccountVault(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "darwin"
	var opens, closes atomic.Int32
	home := t.TempDir()
	m.pool.openVault = func(string) (string, func() error, error) {
		opens.Add(1)
		return home, func() error { closes.Add(1); return nil }, nil
	}
	a, err := m.CreateAccount("Selected")
	if err != nil || m.SelectAccount(a.ID) != nil {
		t.Fatal("could not select fixture account", err)
	}
	const n = 4
	var wg sync.WaitGroup
	var handles [n]*Manager
	var releases [n]func()
	var failures [n]error
	for i := range n {
		wg.Go(func() { handles[i], releases[i], failures[i] = m.leaseAccount(t.Context(), false) })
	}
	wg.Wait()
	for _, rel := range releases {
		if rel != nil {
			defer rel()
		}
	}
	for i, err := range failures {
		if err != nil || handles[i].accountID != a.ID || handles[i].privateRoot() != home {
			t.Fatalf("run %d did not get the shared vault: %v", i, err)
		}
	}
	if status := m.Status(); opens.Load() != 1 || closes.Load() != 0 || !status.Running || status.AccountMaintenance {
		t.Fatal("concurrent leases must share an attachment", opens.Load(), closes.Load())
	}
	// Runs keep the account they opened on; only new sessions follow a switch.
	if err := m.SelectAccount(localAccount); err != nil {
		t.Fatal("switching must not wait for running sessions", err)
	}
	if h, rel, err := m.leaseAccount(t.Context(), false); err != nil || h.accountID != localAccount || handles[0].accountID != a.ID || handles[0].privateRoot() != home {
		t.Fatal("a switch moved a running session or missed the new one", err)
	} else {
		rel()
	}
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteAccount(a.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("deletion allowed while mounted", err)
	}
	if _, _, err := m.accountLease(); !errors.Is(err, ErrBusy) {
		t.Fatal("exclusive operation overlapped runs", err)
	}
	for _, rel := range releases[:n-1] {
		rel()
		rel()
	}
	if closes.Load() != 0 || handles[n-1].privateRoot() != home || !m.Status().Running {
		t.Fatal("closing one run detached another run's vault")
	}
	releases[n-1]()
	if closes.Load() != 1 || m.Status().Running || handles[n-1].privateRoot() == home {
		t.Fatal("last lease did not detach exactly once")
	}
	_, exclusive, err := m.accountLease()
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive()
	if status := m.Status(); !status.Running || !status.AccountMaintenance {
		t.Fatal("maintenance must be distinguishable from a running task")
	}
	if err := m.SelectAccount(localAccount); !errors.Is(err, ErrBusy) {
		t.Fatalf("switching during exclusive maintenance: %v", err)
	}
	if _, _, err := m.leaseAccount(t.Context(), false); !errors.Is(err, ErrBusy) {
		t.Fatal("new run overlapped exclusive operation", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := m.leaseAccount(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled reservation was admitted", err)
	}
}

func TestFailedVaultDetachRecoversWithoutRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		m.hostOS = "darwin"
		home := t.TempDir()
		var closes atomic.Int32
		m.pool.openVault = func(string) (string, func() error, error) {
			return home, func() error {
				if closes.Add(1) < 3 {
					return errors.New("busy")
				}
				return nil
			}, nil
		}
		a, err := m.CreateAccount("Busy")
		if err != nil || m.SelectAccount(a.ID) != nil {
			t.Fatal("could not select fixture account", err)
		}
		_, release, err := m.leaseAccount(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		release()
		time.Sleep(3 * time.Second) // one failed retry
		synctest.Wait()
		if _, _, err := m.leaseAccount(t.Context(), false); !errors.Is(err, errStorageClosing) || closes.Load() != 2 {
			t.Fatal("admitted a session before the vault closed", closes.Load(), err)
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if _, release, err = m.leaseAccount(t.Context(), false); err != nil || closes.Load() != 3 {
			t.Fatal("still blocked after the vault closed", closes.Load(), err)
		}
		release()
	})
}

func TestRetireTempCompletesBeforeVaultDetach(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "darwin"
	home := t.TempDir()
	var detachedWithLeftovers atomic.Bool
	m.pool.openVault = func(string) (string, func() error, error) {
		return home, func() error {
			entries, err := os.ReadDir(filepath.Join(home, "tmp"))
			if err == nil && len(entries) > 0 {
				detachedWithLeftovers.Store(true)
			}
			return nil
		}, nil
	}
	a, err := m.CreateAccount("Cleanup")
	if err != nil || m.SelectAccount(a.ID) != nil {
		t.Fatal("could not select fixture account", err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	runTmp := filepath.Join(h.tempRoot(), "run-1")
	if err := os.MkdirAll(filepath.Join(runTmp, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runTmp, "nested", "blob"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	h.retireTemp(runTmp)
	// The original path must be gone immediately after rename.
	if _, err := os.Lstat(runTmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("active run temp path still exists after retireTemp: %v", err)
	}
	release()
	if detachedWithLeftovers.Load() {
		t.Fatal("vault detached before retired temp cleanup completed")
	}
}

package acp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"botsteam/internal/process"
)

// A fake native supervisor makes cancellation/cleanup ordering deterministic,
// without leaving any real process trees or credentials behind.
type quotaSupervisorFixture struct {
	done, stopped chan struct{}
	cleanupErr    error
}

func (s *quotaSupervisorFixture) Done() <-chan struct{} { return s.done }
func (s *quotaSupervisorFixture) CleanupError() error   { return s.cleanupErr }
func (s *quotaSupervisorFixture) Wait() error           { return nil }
func (s *quotaSupervisorFixture) Stop(context.Context) error {
	close(s.stopped)
	close(s.done)
	return s.cleanupErr
}

func seedQuotaCache(t *testing.T, h *Manager) QuotaSnapshot {
	t.Helper()
	cached := quotaSnapshot("1.5.22", []QuotaGroup{{Name: "cached account quota"}}, nil)
	cached.CheckedAt = time.Now().UTC().Add(-10 * time.Minute)
	cached.LastAttemptAt = cached.CheckedAt
	r := h.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if err := h.writeQuotaLocked(cached); err != nil {
		t.Fatal(err)
	}
	return cached
}

func TestQuotaIdentityChangesCancelFlightAndClearCache(t *testing.T) {
	for _, action := range []string{"login", "logout", "delete"} {
		t.Run(action, func(t *testing.T) {
			m, h, _ := quotaAccount(t, "1.5.22")
			seedQuotaCache(t, h)
			m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
			m.pool.removeVault = os.RemoveAll
			m.testCommand = func(args ...string) *exec.Cmd {
				switch {
				case len(args) == 2 && args[0] == "usage" && args[1] == "--json":
					return quotaCommand("ok") // started only through testQuotaProcess
				case len(args) == 1 && args[0] == "--login" && action == "login":
					return quotaCommand("failure") // no OAuth; only exercise login startup
				case len(args) == 0 && action == "logout":
					return quotaCommand("logout")
				default:
					panic("unexpected command in quota lifecycle fixture")
				}
			}
			sup := &quotaSupervisorFixture{done: make(chan struct{}), stopped: make(chan struct{})}
			started := make(chan string, 1)
			m.testQuotaProcess = func(cmd *exec.Cmd) (quotaProcess, error) {
				started <- cmd.Dir
				return sup, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			probed := make(chan error, 1)
			go func() { _, err := h.RefreshQuota(ctx, true); probed <- err }()
			var usageHome string
			select {
			case usageHome = <-started:
			case <-ctx.Done():
				t.Fatal("quota process did not start")
			}
			operation := make(chan error, 1)
			go func() {
				switch action {
				case "login":
					operation <- h.StartLogin()
				case "logout":
					operation <- h.Logout(ctx)
				case "delete":
					operation <- m.DeleteAccount(h.accountID)
				}
			}()
			select {
			case err := <-operation:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("identity change did not wait for and cancel quota")
			}
			select {
			case <-sup.stopped:
			default:
				t.Fatal("in-flight quota process was not stopped")
			}
			if err := <-probed; !errors.Is(err, context.Canceled) {
				t.Fatalf("identity change allowed quota to publish: %v", err)
			}
			if _, err := os.Lstat(usageHome); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("usage HOME still exists: %v", err)
			}
			if _, err := os.Lstat(h.quotaPath()); !errors.Is(err, os.ErrNotExist) || h.Status().Quota != nil {
				t.Fatalf("old quota cache still visible: %v", err)
			}
			if action == "logout" {
				if probe := h.readProbe(); probe.SignedIn == nil || *probe.SignedIn {
					t.Fatal("logout was not confirmed")
				}
			}
			if action == "login" && !waitQuotaState(ctx, m, func() bool { return m.pool.users == 0 }) {
				h.CancelLogin()
				t.Fatal("login fixture did not release the account")
			}
		})
	}
}

func TestQuotaUnconfirmedCleanupIsAdmissionFailure(t *testing.T) {
	for _, phase := range []string{"process finished", "probe deadline"} {
		t.Run(phase, func(t *testing.T) {
			m, h, _ := quotaAccount(t, "1.5.22")
			cached := seedQuotaCache(t, h)
			m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
			sup := &quotaSupervisorFixture{done: make(chan struct{}), stopped: make(chan struct{}), cleanupErr: process.ErrCleanupUnknown}
			var usageHome string
			m.testQuotaProcess = func(cmd *exec.Cmd) (quotaProcess, error) {
				usageHome = cmd.Dir
				return sup, nil
			}
			deadline := 5 * time.Second
			if phase == "process finished" {
				close(sup.done)
			} else {
				deadline = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), deadline)
			defer cancel()
			path, version, err := h.Executable()
			if err != nil {
				t.Fatal(err)
			}
			flight := &quotaFlight{done: make(chan struct{}), cancel: cancel, waiters: 1}
			m.pool.mu.Lock()
			h.quotaFlight = flight
			m.pool.mu.Unlock()
			h.finishQuota(ctx, flight, path, version)
			if !errors.Is(flight.err, process.ErrCleanupUnknown) || flight.result.Status != "" || phase == "probe deadline" && !errors.Is(flight.err, context.DeadlineExceeded) {
				t.Fatalf("cleanup was downgraded to a quota snapshot: %+v %v", flight.result, flight.err)
			}
			if _, err := os.Stat(usageHome); err != nil {
				t.Fatalf("unconfirmed process lost its isolated HOME: %v", err)
			}
			if q := h.Status().Quota; q == nil || q.LastError != nil || !q.LastAttemptAt.Equal(cached.LastAttemptAt) {
				t.Fatalf("cleanup failure overwrote cached quota: %+v", q)
			}
			if _, err := h.RefreshQuota(t.Context(), true); !errors.Is(err, process.ErrCleanupUnknown) {
				t.Fatalf("cleanup uncertainty did not block subsequent probes: %v", err)
			}
		})
	}
}

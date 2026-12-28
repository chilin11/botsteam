package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"botsteam/internal/process"
)

var errStorageClosing = errors.New("Antigravity account storage has not closed yet; BotsTeam keeps retrying, and new sessions and account switching resume once it closes")

// Separate the slow attach/detach from the registry lock. Settings and
// reservations stay responsive while a disk image is opening or closing.
type vaultUse struct {
	mu        sync.Mutex
	users     int
	detach    func() error
	cleanupWG sync.WaitGroup
}

func (m *Manager) accountBusy() bool {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	return r.pool.users != 0
}

// Acquire is an exclusive reservation for account maintenance, not a Run slot.
func (m *Manager) Acquire() (func(), error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	return r.reserveAccountLocked(true)
}

func (r *Manager) maintenanceLocked() bool {
	return r.pool.exclusive || r.pool.cleanupPending != 0 || r.host() == "windows" && r.installRunning()
}

func (r *Manager) reserveAccountLocked(exclusive bool) (func(), error) {
	if err := r.pool.blocked(); err != nil {
		return nil, err
	}
	if r.suspension() != nil {
		return nil, ErrSuspended
	}
	if r.maintenanceLocked() || (exclusive && r.pool.users != 0) {
		return nil, ErrBusy
	}
	r.pool.users++
	r.pool.exclusive = exclusive
	return sync.OnceFunc(func() {
		r.pool.mu.Lock()
		defer r.pool.mu.Unlock()
		r.pool.users--
		r.pool.exclusive = false
	}), nil
}

func (m *Manager) runtimeReady() error {
	if m.root().testCommand != nil {
		return nil
	}
	_, _, err := m.Executable()
	return err
}

func (m *Manager) accountLease() (*Manager, func(), error) {
	return m.leaseAccount(context.Background(), true)
}

func (m *Manager) leaseAccount(ctx context.Context, exclusive bool) (*Manager, func(), error) {
	return m.leaseAccountMode(ctx, exclusive, false)
}

// leaseAccountForRuntime checks the managed runtime after account/suspension
// validation and before mounting or creating an encrypted account vault.
func (m *Manager) leaseAccountForRuntime(ctx context.Context, exclusive bool) (*Manager, func(), error) {
	return m.leaseAccountMode(ctx, exclusive, true)
}

func (m *Manager) leaseAccountMode(ctx context.Context, exclusive, requireRuntime bool) (*Manager, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	h, unreserve, err := m.bindAccount(exclusive)
	if err != nil {
		return nil, nil, err
	}
	if requireRuntime {
		if err = h.runtimeReady(); err != nil {
			unreserve()
			return nil, nil, err
		}
	}
	unmount, err := h.useVault(ctx)
	if err != nil {
		unreserve()
		return nil, nil, err
	}
	release := sync.OnceFunc(func() { unmount(); unreserve() })
	if err = ctx.Err(); err == nil && h.suspension() != nil {
		err = ErrSuspended
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return h, release, nil
}

func (m *Manager) bindAccount(exclusive bool) (*Manager, func(), error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	l, err := r.listLocked()
	if err != nil {
		return nil, nil, err
	}
	if m.owner != nil && l.Active != m.accountID {
		return nil, nil, errAccountChanged
	}
	h := r.handleLocked(l.Active)
	if err := r.accountAdmissionLocked(l.Active); err != nil {
		return nil, nil, err
	}
	release, err := r.reserveAccountLocked(exclusive)
	return h, release, err
}

func (h *Manager) useVault(ctx context.Context) (func(), error) {
	v, r := &h.vault, h.root()
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.pool.mu.Lock()
	storageErr := r.pool.blocked() // another process tree or a detach may be unconfirmed
	r.pool.mu.Unlock()
	if storageErr != nil {
		return nil, storageErr
	}
	if v.users == 0 && h.managed() {
		open := r.pool.openVault
		if open == nil {
			open = openAccountVault
		}
		home, detach, err := open(h.dir)
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		h.mounted = home
		h.mu.Unlock()
		v.detach = detach
	}
	if v.users == 0 && !(h.host() == "windows" && h.managed()) {
		if err := h.clearSSHGate(); err != nil {
			if v.detach != nil {
				h.detachVault()
			}
			return nil, err
		}
	}
	v.users++
	return sync.OnceFunc(h.releaseVault), nil
}

// Only called on a new, unpublished handle while the registry is locked.
func (h *Manager) adoptNewVault(home string, detach func() error) func() {
	h.mounted = home
	h.vault.detach = detach
	h.vault.users = 1
	return sync.OnceFunc(h.releaseVault)
}

func (h *Manager) releaseVault() {
	v := &h.vault
	v.mu.Lock()
	defer v.mu.Unlock()
	v.users--
	if v.users == 0 && v.detach != nil {
		h.detachVault()
	}
}

func (p *accountPool) blocked() error {
	if p.cleanupPending != 0 {
		return process.ErrCleanupUnknown
	}
	return p.storageErr
}

// Called before the launching operation drops its own reservation. If Stop
// timed out, Done only means the supervisor finished; require positive native
// cleanup confirmation as well. An unconfirmed final result keeps the vault
// lease (and admission fence) until this BotsTeam process exits.
func (h *Manager) cleanupAfterProcess(tmp string, done <-chan struct{}, result func() error, stopErr error) {
	if stopErr == nil {
		h.retireTemp(tmp)
		return
	}
	v, r := &h.vault, h.root()
	v.mu.Lock()
	r.pool.mu.Lock()
	v.users++
	r.pool.cleanupPending++
	r.pool.mu.Unlock()
	v.mu.Unlock()
	go func() {
		<-done
		if result() != nil {
			return
		}
		h.retireTemp(tmp)
		h.releaseVault()
		r.pool.mu.Lock()
		r.pool.cleanupPending--
		r.pool.mu.Unlock()
	}()
}

// retireTemp moves a finished Run's temporary directory out of the active path
// and removes it asynchronously while the vault stays mounted. detachVault
// waits on cleanupWG before invoking hdiutil detach so unmount never races.
func (h *Manager) retireTemp(path string) {
	if path == "" {
		return
	}
	v := &h.vault
	v.mu.Lock()
	if !h.managed() || v.users <= 0 {
		v.mu.Unlock()
		_ = os.RemoveAll(path)
		return
	}
	target := path
	retired := filepath.Join(filepath.Dir(path), ".retired-"+filepath.Base(path))
	if err := os.Rename(path, retired); err == nil {
		target = retired
	}
	v.cleanupWG.Add(1)
	v.mu.Unlock()
	go func() {
		defer v.cleanupWG.Done()
		_ = os.RemoveAll(target)
	}()
}

func (h *Manager) detachVault() {
	h.vault.cleanupWG.Wait()
	detach := h.vault.detach
	err := detach()
	h.vault.detach = nil
	h.mu.Lock()
	h.mounted = ""
	h.mu.Unlock()
	if err != nil {
		r := h.root()
		r.pool.mu.Lock()
		r.pool.storageErr = errStorageClosing
		r.pool.detachRetries++
		r.pool.mu.Unlock()
		go r.retryDetach(detach)
	}
}

// retryDetach keeps admission blocked until the vault is confirmed closed, then
// lifts the block without a restart.
func (r *Manager) retryDetach(detach func() error) {
	for delay := 2 * time.Second; ; delay = min(2*delay, time.Minute) {
		time.Sleep(delay)
		if detach() == nil {
			break
		}
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.pool.detachRetries--; r.pool.detachRetries == 0 {
		r.pool.storageErr = nil
	}
}

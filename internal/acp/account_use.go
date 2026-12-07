package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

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

func (r *Manager) reserveAccountLocked(exclusive bool) (func(), error) {
	if r.pool.storageErr != nil {
		return nil, r.pool.storageErr
	}
	if r.suspension() != nil {
		return nil, ErrSuspended
	}
	if r.pool.exclusive || (exclusive && r.pool.users != 0) {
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
	if r.localDefaultOnly() && !r.consentLocked() {
		return nil, nil, ErrLocalAccountConsent
	}
	if r.pool.isolatedOnly && !h.managed() {
		return nil, nil, ErrNoAccount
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
	storageErr := r.pool.storageErr // a preceding last user may have failed to detach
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
	if v.users == 0 {
		if err := h.clearSSHGate(); err != nil {
			if v.detach != nil {
				h.detachVault()
			}
			return nil, err
		}
	}
	v.users++
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.users--
		if v.users != 0 || v.detach == nil {
			return
		}
		h.detachVault()
	}, nil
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
	err := h.vault.detach()
	h.vault.detach = nil
	h.mu.Lock()
	h.mounted = ""
	h.mu.Unlock()
	if err != nil {
		r := h.root()
		r.pool.mu.Lock()
		r.pool.storageErr = errors.New("Antigravity account storage did not close; switching and new sessions are blocked until recovery")
		r.pool.mu.Unlock()
	}
}

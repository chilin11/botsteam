package acp

import (
	"context"
	"errors"
	"time"
)

func (m *Manager) sidecarPath(file string) string {
	if m != nil && m.managed() {
		return file + "." + m.accountID + ".acp.json"
	}
	return file + ".acp.json"
}

// Log out only inside a named account vault. Never alter the shared default
// login; use the capability provided by the official runtime.
func (m *Manager) Logout(ctx context.Context) (retErr error) {
	if m.owner == nil {
		h, err := m.activeHandle("", false)
		if err != nil {
			return err
		}
		return h.Logout(ctx)
	}
	if !m.managed() {
		return errors.New("sign out of the shared account in the official Antigravity client")
	}
	target, resume, err := m.quiesceQuota(ctx, "")
	if err != nil {
		return err
	}
	defer resume()
	h, release, err := target.leaseAccountForRuntime(ctx, true)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	p, err := h.start(ctx, h.privateRoot(), nil)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, p.stop()) }()
	if !p.logout {
		return errors.New("this Antigravity version does not offer ACP logout")
	}
	if err = p.conn.Call(ctx, "logout", map[string]any{}, nil); err != nil {
		return err
	}
	no := false
	h.writeProbe(probeCache{SignedIn: &no, CheckedAt: time.Now().UTC(), Models: []Model{}})
	r := h.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	return h.clearQuotaLocked()
}

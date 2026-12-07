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

// Log out only inside a named account vault. Never erase files or revoke the
// default Mac login; use the capability provided by the official runtime.
func (m *Manager) Logout(ctx context.Context) error {
	if !m.managed() || m.localDefaultOnly() {
		return errors.New("sign out of the shared account in the official Antigravity client")
	}
	h, release, err := m.leaseAccountForRuntime(ctx, true)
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
	defer p.stop()
	if !p.logout {
		return errors.New("this Antigravity version does not offer ACP logout")
	}
	if err = p.conn.Call(ctx, "logout", map[string]any{}, nil); err != nil {
		return err
	}
	no := false
	h.writeProbe(probeCache{SignedIn: &no, CheckedAt: time.Now().UTC(), Models: []Model{}})
	return nil
}

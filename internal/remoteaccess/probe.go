package remoteaccess

import (
	"crypto/subtle"
	"time"
)

// ProbeLifetime bounds one public-address check (DNS + TLS + tunnel round trip).
const ProbeLifetime = 30 * time.Second

// BeginProbe starts a public-address check. The local UI asks the backend to
// fetch <public URL>/api/remote-access/probe with this nonce; only a request
// that travelled through the user's proxy back to THIS process can echo it.
// A new check replaces the previous one.
func (m *Manager) BeginProbe() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.probe = "btq_" + randomSecret()
	m.probeExpires = time.Now().Add(ProbeLifetime)
	return m.probe
}

// MatchProbe consumes the nonce once. It reveals nothing else, so it is safe
// on the public side even while remote access is still switched off.
func (m *Manager) MatchProbe(nonce string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.probe == "" || nonce == "" || time.Now().After(m.probeExpires) || subtle.ConstantTimeCompare([]byte(nonce), []byte(m.probe)) != 1 {
		return false
	}
	m.probe = ""
	return true
}

// EndProbe drops an unfinished check.
func (m *Manager) EndProbe(nonce string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.probe == nonce {
		m.probe = ""
	}
}

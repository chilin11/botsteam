package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"botsteam/internal/piruntime"
)

// Automatic account switching after a quota / rate-limit stop is an explicit,
// default-off user choice (user-accepted risk: Google's consumer-plan FAQ says
// automated account rotation is not supported). Only a provider-stated reset
// temporarily excludes an account from automatic selection, in memory. When the
// account in use stops, the next signed-in account becomes the account in use
// and stays so until it stops too (wrapping around the list). Within one task
// an account is not retried. Requests are never altered.

type rotationConfig struct {
	Enabled bool `json:"enabled"`
}

func (m *Manager) AutoRotate() bool {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	return r.autoRotateLocked()
}

func (r *Manager) autoRotateLocked() bool {
	var c rotationConfig
	b, err := os.ReadFile(filepath.Join(r.dir, "rotation.json"))
	return err == nil && json.Unmarshal(b, &c) == nil && c.Enabled
}

func (m *Manager) SetAutoRotate(enabled bool) error {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.host() == "windows" {
		if r.maintenanceLocked() {
			return ErrBusy
		}
		if enabled && r.isolationStatus() != isolationReady {
			return ErrIsolationUnverified
		}
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(rotationConfig{Enabled: enabled})
	return writeFileAtomic(filepath.Join(r.dir, "rotation.json"), b)
}

// Rotation is one automatic account switch, reported to the task's chat.
type Rotation struct {
	FromID string `json:"-"`
	ToID   string `json:"-"`
	From   string `json:"from"`
	To     string `json:"to"`
}

var errNoRotation = errors.New("no other signed-in Antigravity account is available")

func (m *Manager) noteLimit(diagnostic string) {
	if !m.managed() {
		return
	}
	delay := piruntime.ResetDelay(diagnostic)
	if delay == 0 {
		return
	}
	until := time.Now().Add(delay)
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if until.After(m.rotationAfter) {
		m.rotationAfter = until
	}
}

// RotateAfterLimit switches, if the user enabled it, away from the account the
// stopped session actually used (recorded at open). Only an unkeyed legacy
// caller uses the active account. Select the next signed-in account that this
// task has not tried (tried holds account IDs). Other Runs keep the account they
// opened with; only new sessions follow the switch. If a concurrent task already
// moved the selection to an untried signed-in account, this task follows it
// instead of advancing again. Account maintenance (sign-in, checks) blocks it.
func (m *Manager) RotateAfterLimit(sessionDir, sessionID string, tried []string) (Rotation, error) {
	r, session := m.root(), sessionKey(sessionDir, sessionID)
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	used := r.pool.sessionAccount[session]
	delete(r.pool.sessionAccount, session)
	if !r.autoRotateLocked() || r.host() == "windows" && r.isolationStatus() != isolationReady {
		return Rotation{}, errNoRotation
	}
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return Rotation{}, err
	}
	defer unlock()
	l, err := r.listLocked()
	if err != nil {
		return Rotation{}, err
	}
	if r.pool.storageErr != nil {
		return Rotation{}, r.pool.storageErr
	}
	if r.maintenanceLocked() {
		return Rotation{}, ErrBusy
	}
	if used == "" {
		if session != "" { // a missing/evicted receipt cannot identify a failed run
			return Rotation{}, errNoRotation
		}
		used = l.Active
	}
	current := r.handleLocked(used)
	if !current.managed() {
		return Rotation{}, errNoRotation
	}
	skip := map[string]bool{used: true}
	for _, id := range tried {
		skip[id] = true
	}
	signedIn := func(id string) (string, bool) {
		h := r.handleLocked(id)
		if skip[id] || !h.managed() || time.Now().Before(h.rotationAfter) {
			return "", false
		}
		p := h.readProbe()
		return p.Account, p.SignedIn != nil && *p.SignedIn && p.Account != ""
	}
	from := current.readProbe().Account
	if to, ok := signedIn(l.Active); ok {
		return Rotation{FromID: used, ToID: l.Active, From: from, To: to}, nil
	}
	start := 0
	for i, a := range l.Items {
		if a.ID == used {
			start = i
		}
	}
	for step := 1; step < len(l.Items); step++ {
		a := l.Items[(start+step)%len(l.Items)]
		to, ok := signedIn(a.ID)
		if !ok {
			continue
		}
		l.Active = a.ID
		if err := r.saveAccounts(l); err != nil {
			return Rotation{}, err
		}
		return Rotation{FromID: used, ToID: a.ID, From: from, To: to}, nil
	}
	return Rotation{}, errNoRotation
}

// noteSessionAccount records which account a session opened on, for rotation.
func (r *Manager) noteSessionAccount(session, account string) {
	if session == "" {
		return
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.pool.sessionAccount == nil {
		r.pool.sessionAccount = map[string]string{}
	}
	if len(r.pool.sessionAccount) >= 256 { // bounded: entries are consumed by rotation
		for k := range r.pool.sessionAccount {
			delete(r.pool.sessionAccount, k)
			break
		}
	}
	r.pool.sessionAccount[session] = account
}

// sessionKey identifies one engine session (Pi SessionDir + SessionID).
func sessionKey(dir, id string) string {
	if id == "" {
		return ""
	}
	return dir + "\x00" + id
}

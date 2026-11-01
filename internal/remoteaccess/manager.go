// Package remoteaccess manages opt-in remote UI access, independently of local
// desktop sessions, Pi run identities and the Electron Browser host identity.
package remoteaccess

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrConflict     = errors.New("remote access settings changed; reload and try again")
	ErrUnauthorized = errors.New("invalid remote credentials or remote access disabled")
	ErrRateLimited  = errors.New("too many login attempts; try again in one minute")
)

const SessionLifetime = 30 * 24 * time.Hour

// Config contains a recoverable secret so it can be shown ONLY in the local UI.
// It is stored as an atomic 0600 file, never in the project database or events.
type Config struct {
	Enabled  bool   `json:"enabled"`
	Token    string `json:"token"`
	Revision uint64 `json:"revision"`
}

type Manager struct {
	mu            sync.Mutex
	path          string
	config        Config
	changed       chan struct{}
	failures      int
	failureWindow time.Time
}

type Identity struct {
	CSRF    string
	Expires time.Time
	Changed <-chan struct{}
	Bearer  bool
}

func randomSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func New(path string) (*Manager, error) {
	m := &Manager{path: path, changed: make(chan struct{})}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		m.config = Config{Token: "bt_" + randomSecret(), Revision: 1}
		if err = m.persist(m.config); err != nil {
			return nil, err
		}
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return nil, errors.New("remote access config must be a private regular file (0600)")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 4097))
	d.DisallowUnknownFields()
	if err = d.Decode(&m.config); err != nil {
		return nil, errors.New("invalid remote access config")
	}
	if d.Decode(new(any)) != io.EOF || m.config.Revision == 0 || !validToken(m.config.Token) {
		return nil, errors.New("invalid remote access config")
	}
	return m, nil
}

func validToken(token string) bool {
	if len(token) != 67 || !strings.HasPrefix(token, "bt_") {
		return false
	}
	_, err := hex.DecodeString(token[3:])
	return err == nil
}

func (m *Manager) persist(c Config) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.path), ".remote-access-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(raw, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, m.path); err != nil {
		return err
	}
	if dir, e := os.Open(filepath.Dir(m.path)); e == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func (m *Manager) View() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

// Update persists before publishing changes. Revision fencing protects multiple
// local windows; every actual change revokes cookies and cancels open streams.
func (m *Manager) Update(revision uint64, enabled *bool, rotate bool) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision != m.config.Revision {
		return Config{}, ErrConflict
	}
	next := m.config
	if enabled != nil {
		next.Enabled = *enabled
	}
	if rotate {
		next.Token = "bt_" + randomSecret()
	}
	if next == m.config {
		return m.config, nil
	}
	next.Revision++
	if next.Revision == 0 {
		return Config{}, errors.New("remote access revision exhausted")
	}
	if err := m.persist(next); err != nil {
		return Config{}, errors.New("could not save remote access settings")
	}
	m.config = next
	close(m.changed)
	m.changed = make(chan struct{})
	m.failures = 0
	return next, nil
}

func matches(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func sign(token, purpose, host, value string) string {
	h := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(h, "%s\x00%s\x00%s", purpose, host, value)
	return hex.EncodeToString(h.Sum(nil))
}

func (m *Manager) Login(host, token string) (string, Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if now.Sub(m.failureWindow) >= time.Minute {
		m.failureWindow = now
		m.failures = 0
	}
	if m.failures >= 30 {
		return "", Identity{}, ErrRateLimited
	}
	if !m.config.Enabled || !matches(token, m.config.Token) {
		m.failures++
		return "", Identity{}, ErrUnauthorized
	}
	m.failures = 0
	expires := now.Add(SessionLifetime).Truncate(time.Second)
	payload := fmt.Sprintf("1.%d.%d.%s", m.config.Revision, expires.Unix(), randomSecret())
	cookie := payload + "." + sign(m.config.Token, "session", host, payload)
	return cookie, Identity{CSRF: sign(m.config.Token, "csrf", host, cookie), Expires: expires, Changed: m.changed}, nil
}

func (m *Manager) Authenticate(host, cookie, bearer string) (Identity, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.config.Enabled {
		return Identity{}, false
	}
	if bearer != "" && matches(bearer, m.config.Token) {
		return Identity{Bearer: true, Changed: m.changed}, true
	}
	parts := strings.Split(cookie, ".")
	if len(parts) != 5 || parts[0] != "1" || len(parts[3]) != 64 || len(parts[4]) != 64 {
		return Identity{}, false
	}
	revision, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || revision != m.config.Revision {
		return Identity{}, false
	}
	expires, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || expires <= time.Now().Unix() {
		return Identity{}, false
	}
	payload := strings.Join(parts[:4], ".")
	if !matches(parts[4], sign(m.config.Token, "session", host, payload)) {
		return Identity{}, false
	}
	return Identity{CSRF: sign(m.config.Token, "csrf", host, cookie), Expires: time.Unix(expires, 0), Changed: m.changed}, true
}

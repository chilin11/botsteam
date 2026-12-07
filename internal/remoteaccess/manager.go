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
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"botsteam/internal/safefile"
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
	Enabled         bool   `json:"enabled"`
	Token           string `json:"token"`
	Revision        uint64 `json:"revision"`
	SessionRevision uint64 `json:"session_revision,omitempty"`
	PublicURL       string `json:"public_url,omitempty"`
	// LANEnabled admits direct cleartext HTTP from private-network peers for
	// paired devices only (opt-in, trusted Wi-Fi). Off by default.
	LANEnabled bool `json:"lan_enabled,omitempty"`
}

type Manager struct {
	mu            sync.Mutex
	path          string
	devicesPath   string
	config        Config
	changed       chan struct{}
	lanChanged    chan struct{}
	failures      int
	failureWindow time.Time
	devices       []Device
	pairing       *pairingWindow
	revoked       map[string]chan struct{}
	lastSeenWrite map[string]time.Time
	probe         string // one-time nonce of a running public-address check
	probeExpires  time.Time
}

type Identity struct {
	CSRF    string
	Expires time.Time
	Changed <-chan struct{}
	Bearer  bool
	// DeviceID is set for paired-device sessions; Revoked closes when that
	// device is removed so its open streams end immediately.
	DeviceID string
	Revoked  <-chan struct{}
}

func randomSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func New(path string) (*Manager, error) {
	m := &Manager{path: path, devicesPath: filepath.Join(filepath.Dir(path), "remote-devices.json"), changed: make(chan struct{}), lanChanged: make(chan struct{}), revoked: map[string]chan struct{}{}, lastSeenWrite: map[string]time.Time{}}
	devices, err := loadDevices(m.devicesPath)
	if err != nil {
		return nil, err
	}
	m.devices = devices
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
	if !safefile.PrivateRegular(path, info) || info.Size() > 4096 {
		return nil, errors.New("remote access config must be a private regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("remote access config changed while opening")
	}
	d := json.NewDecoder(io.LimitReader(f, 4097))
	d.DisallowUnknownFields()
	if err = d.Decode(&m.config); err != nil {
		return nil, errors.New("invalid remote access config")
	}
	if d.Decode(new(any)) != io.EOF || m.config.Revision == 0 || m.config.SessionRevision > m.config.Revision || !validToken(m.config.Token) {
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
	return writePrivate(m.path, raw)
}

// writePrivate replaces path with a private file and syncs the directory where supported.
func writePrivate(path string, raw []byte) error {
	f, err := safefile.CreatePrivateTemp(filepath.Dir(path), ".remote-access-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	_, err = f.Write(append(raw, '\n'))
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
	if err = os.Rename(name, path); err != nil {
		return err
	}
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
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

// Update preserves the existing configuration API for access enable/rotation.
func (m *Manager) Update(revision uint64, enabled *bool, rotate bool) (Config, error) {
	return m.Configure(revision, enabled, nil, rotate)
}

// Configure persists before publishing changes and fences concurrent edits.
// Address-only changes neither grant access nor revoke existing sessions.
func (m *Manager) Configure(revision uint64, enabled *bool, publicURL *string, rotate bool) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision != m.config.Revision {
		return Config{}, ErrConflict
	}
	next := m.config
	if publicURL != nil {
		normalized, err := NormalizePublicURL(*publicURL)
		if err != nil {
			return Config{}, err
		}
		next.PublicURL = normalized
	}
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
	authChanged := next.Enabled != m.config.Enabled || next.Token != m.config.Token
	next.SessionRevision = sessionRevision(m.config)
	if authChanged {
		next.SessionRevision = next.Revision
	}
	if err := m.persist(next); err != nil {
		return Config{}, errors.New("could not save remote access settings")
	}
	m.config = next
	if authChanged {
		close(m.changed)
		m.changed = make(chan struct{})
		m.failures = 0
		m.pairing = nil // a pairing code never outlives the switch or Token it was issued under
	}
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

// Login accepts the shared Token or a paired device's own Token. Device
// sessions carry the device ID, so removing that device revokes them.
func (m *Manager) Login(host, token string) (string, Identity, error) {
	return m.LoginWith(host, token, true)
}

// LoginWith signs in with a device Token, or also the shared Token when
// allowShared. Cleartext LAN logins pass false so the master Token never
// crosses an unencrypted network.
func (m *Manager) LoginWith(host, token string, allowShared bool) (string, Identity, error) {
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
	if !m.config.Enabled {
		m.failures++
		return "", Identity{}, ErrUnauthorized
	}
	expires := now.Add(SessionLifetime).Truncate(time.Second)
	var payload, deviceID string
	if allowShared && matches(token, m.config.Token) {
		payload = fmt.Sprintf("1.%d.%d.%s", sessionRevision(m.config), expires.Unix(), randomSecret())
	} else if device, ok := m.deviceByToken(token); ok {
		deviceID = device.ID
		payload = fmt.Sprintf("2.%d.%d.%s.%s", sessionRevision(m.config), expires.Unix(), deviceID, randomSecret())
		if index, found := m.deviceByID(deviceID); found {
			m.touch(index, now)
		}
	} else {
		m.failures++
		return "", Identity{}, ErrUnauthorized
	}
	m.failures = 0
	cookie := payload + "." + sign(m.config.Token, "session", host, payload)
	identity := Identity{CSRF: sign(m.config.Token, "csrf", host, cookie), Expires: expires, Changed: m.changed, DeviceID: deviceID}
	if deviceID != "" {
		identity.Revoked = m.revokedChannel(deviceID)
	}
	return cookie, identity, nil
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
	deviceID := ""
	switch {
	case len(parts) == 5 && parts[0] == "1":
	case len(parts) == 6 && parts[0] == "2" && validDeviceID(parts[3]):
		deviceID = parts[3]
	default:
		return Identity{}, false
	}
	last := len(parts) - 1
	if len(parts[last-1]) != 64 || len(parts[last]) != 64 {
		return Identity{}, false
	}
	revision, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || revision != sessionRevision(m.config) {
		return Identity{}, false
	}
	expires, err := strconv.ParseInt(parts[2], 10, 64)
	now := time.Now()
	if err != nil || expires <= now.Unix() {
		return Identity{}, false
	}
	payload := strings.Join(parts[:last], ".")
	if !matches(parts[last], sign(m.config.Token, "session", host, payload)) {
		return Identity{}, false
	}
	identity := Identity{CSRF: sign(m.config.Token, "csrf", host, cookie), Expires: time.Unix(expires, 0), Changed: m.changed}
	if deviceID != "" {
		index, ok := m.deviceByID(deviceID)
		if !ok {
			return Identity{}, false // removed device: its signed cookie is no longer accepted
		}
		m.touch(index, now)
		identity.DeviceID, identity.Revoked = deviceID, m.revokedChannel(deviceID)
	}
	return identity, true
}

var ErrInvalidPublicURL = errors.New("use an HTTPS server origin without credentials, path, query or fragment")

// Empty removes the saved address. Never echo rejected input: it can contain
// credentials accidentally pasted into the address field.
func NormalizePublicURL(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}
	if len(input) > 2048 || strings.ContainsAny(input, "\\?#\x00\r\n\t ") {
		return "", ErrInvalidPublicURL
	}
	u, err := url.Parse(input)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Opaque != "" || u.Hostname() == "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.HasSuffix(u.Host, ":") {
		return "", ErrInvalidPublicURL
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) == nil {
		for _, c := range host {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
				return "", ErrInvalidPublicURL
			}
		}
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", ErrInvalidPublicURL
		}
		if n == 443 {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return "https://" + host, nil
}

func sessionRevision(config Config) uint64 {
	if config.SessionRevision != 0 {
		return config.SessionRevision
	}
	return config.Revision // old configurations and their cookies remain valid
}

// ConfigureLAN switches direct LAN access. It never revokes HTTPS sessions;
// open LAN streams end through LANChanged and new LAN requests are refused.
func (m *Manager) ConfigureLAN(revision uint64, enabled bool) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision != m.config.Revision {
		return Config{}, ErrConflict
	}
	if m.config.LANEnabled == enabled {
		return m.config, nil
	}
	next := m.config
	next.LANEnabled = enabled
	next.SessionRevision = sessionRevision(m.config)
	if next.Revision++; next.Revision == 0 {
		return Config{}, errors.New("remote access revision exhausted")
	}
	if err := m.persist(next); err != nil {
		return Config{}, errors.New("could not save remote access settings")
	}
	m.config = next
	close(m.lanChanged)
	m.lanChanged = make(chan struct{})
	if m.pairing != nil && m.pairing.lan {
		m.pairing = nil
	}
	return next, nil
}

// LANChanged closes when LAN access is switched; LAN streams watch it.
func (m *Manager) LANChanged() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lanChanged
}

// IsLANHost reports a Host header naming a private IPv4 literal (RFC 1918,
// or the 100.64/10 range Tailscale uses), with an optional port. DNS names
// are refused so a rebinding website cannot pose as the computer.
func IsLANHost(host string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, ""
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	ip := net.ParseIP(h)
	if ip == nil || ip.To4() == nil || strings.Contains(h, ":") || ip.String() != h {
		return false
	}
	return PrivatePeer(ip)
}

var tailnet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

// PrivatePeer reports a private-network address: RFC 1918, IPv6 ULA (both
// via IsPrivate) or the 100.64/10 range Tailscale assigns to tailnet devices.
func PrivatePeer(ip net.IP) bool {
	return ip != nil && (ip.IsPrivate() || tailnet.Contains(ip))
}

// LANOrigin returns the http origin for a private IPv4 address and port.
func LANOrigin(ip net.IP, port int) (string, bool) {
	host := net.JoinHostPort(ip.String(), strconv.Itoa(port))
	if !IsLANHost(host) {
		return "", false
	}
	return "http://" + host, true
}

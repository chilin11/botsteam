package remoteaccess

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"botsteam/internal/safefile"
)

// Paired devices: each phone or browser redeems a short pairing window once
// and receives its own long-lived Token. Only a SHA-256 of that Token is
// stored, so the devices file is not a set of usable credentials, and one
// device can be revoked without resetting every other connection.

const (
	PairingLifetime  = 2 * time.Minute
	maxPairAttempts  = 5
	MaxDevices       = 20
	maxDevicesFile   = 64 << 10
	lastSeenInterval = time.Minute
)

var (
	ErrPairingUnavailable = errors.New("enable remote access and save an HTTPS address before pairing")
	ErrPairingInvalid     = errors.New("pairing code is invalid or expired; create a new code on the computer")
	ErrTooManyDevices     = errors.New("too many paired devices; remove one on the computer first")
	ErrDeviceNotFound     = errors.New("device not found")
)

type Device struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TokenHash  string `json:"token_hash"`
	CreatedAt  int64  `json:"created_at"`
	LastSeenAt int64  `json:"last_seen_at"`
}

// DeviceView is the local-UI projection; it never includes the Token hash.
type DeviceView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	LastSeenAt int64  `json:"last_seen_at"`
}

func (d Device) view() DeviceView {
	return DeviceView{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt, LastSeenAt: d.LastSeenAt}
}

type devicesFile struct {
	Devices []Device `json:"devices"`
}

type pairingWindow struct {
	code     string // six digits for manual entry
	secret   string // high-entropy value carried only in the QR link fragment
	expires  time.Time
	attempts int
	lan      bool        // issued for a cleartext LAN origin
	redeemed *DeviceView // set once; the window can no longer be redeemed
}

// PairingOffer is returned only to the local desktop UI.
type PairingOffer struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expires_at"` // Unix milliseconds
	Link      string `json:"link"`
}

type PairingStatus struct {
	Active    bool        `json:"active"`
	ExpiresAt int64       `json:"expires_at,omitempty"`
	Device    *DeviceView `json:"device,omitempty"`
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func randomCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func validDeviceID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

// CleanDeviceName bounds untrusted display text from the phone.
func CleanDeviceName(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if count >= 60 {
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			r = ' '
		}
		b.WriteRune(r)
		count++
	}
	name := strings.Join(strings.Fields(b.String()), " ")
	if name == "" {
		return "Phone"
	}
	return name
}

func loadDevices(path string) ([]Device, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !safefile.PrivateRegular(path, info) || info.Size() > maxDevicesFile {
		return nil, errors.New("remote devices file must be a private regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("remote devices file changed while opening")
	}
	var file devicesFile
	d := json.NewDecoder(io.LimitReader(f, maxDevicesFile+1))
	d.DisallowUnknownFields()
	if err = d.Decode(&file); err != nil || d.Decode(new(any)) != io.EOF || len(file.Devices) > MaxDevices {
		return nil, errors.New("invalid remote devices file")
	}
	seen := map[string]bool{}
	for _, device := range file.Devices {
		if !validDeviceID(device.ID) || seen[device.ID] || len(device.TokenHash) != 64 {
			return nil, errors.New("invalid remote devices file")
		}
		if _, err := hex.DecodeString(device.TokenHash); err != nil {
			return nil, errors.New("invalid remote devices file")
		}
		seen[device.ID] = true
	}
	return file.Devices, nil
}

func (m *Manager) persistDevices(devices []Device) error {
	if devices == nil {
		devices = []Device{}
	}
	raw, err := json.Marshal(devicesFile{Devices: devices})
	if err != nil {
		return err
	}
	return writePrivate(m.devicesPath, raw)
}

// Devices lists paired devices for the local UI, oldest first.
func (m *Manager) Devices() []DeviceView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]DeviceView, 0, len(m.devices))
	for _, d := range m.devices {
		out = append(out, d.view())
	}
	return out
}

// Revoke deletes one device, persisting first, and closes its open streams.
// Its cookie sessions stop authenticating immediately.
func (m *Manager) Revoke(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	index := -1
	for i, d := range m.devices {
		if d.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return ErrDeviceNotFound
	}
	next := append(append([]Device{}, m.devices[:index]...), m.devices[index+1:]...)
	if err := m.persistDevices(next); err != nil {
		return errors.New("could not save remote devices")
	}
	m.devices = next
	if ch, ok := m.revoked[id]; ok {
		close(ch)
		delete(m.revoked, id)
	}
	delete(m.lastSeenWrite, id)
	return nil
}

// OpenPairing replaces any previous window for origin: the saved HTTPS
// address, or (with LAN access on) a direct http://<private IPv4>:<port>.
// The link carries the secret in the URL fragment, which browsers never send
// to the server or proxies.
func (m *Manager) OpenPairing(computerName, origin string) (PairingOffer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lan := strings.HasPrefix(origin, "http://") && IsLANHost(strings.TrimPrefix(origin, "http://"))
	if !m.config.Enabled || origin == "" || !(origin == m.config.PublicURL || (lan && m.config.LANEnabled)) {
		return PairingOffer{}, ErrPairingUnavailable
	}
	w := &pairingWindow{code: randomCode(), secret: "btp_" + randomSecret(), expires: time.Now().Add(PairingLifetime).Truncate(time.Millisecond), attempts: maxPairAttempts, lan: lan}
	m.pairing = w
	fragment := url.Values{}
	fragment.Set("v", "1")
	fragment.Set("code", w.secret)
	fragment.Set("name", CleanDeviceName(computerName))
	return PairingOffer{Code: w.code, ExpiresAt: w.expires.UnixMilli(), Link: origin + "/remote-pair.html#" + fragment.Encode()}, nil
}

func (m *Manager) PairingStatus() PairingStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.pairing
	if w == nil {
		return PairingStatus{}
	}
	if w.redeemed != nil {
		device := *w.redeemed
		return PairingStatus{Device: &device}
	}
	if !time.Now().Before(w.expires) {
		m.pairing = nil
		return PairingStatus{}
	}
	return PairingStatus{Active: true, ExpiresAt: w.expires.UnixMilli()}
}

func (m *Manager) ClosePairing() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pairing = nil
}

// Redeem consumes the open window with either its six-digit code or QR
// secret and issues a new device Token. Wrong guesses burn the window after a
// few attempts and also count toward the shared login rate limit.
func (m *Manager) Redeem(credential, deviceName string) (string, DeviceView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if now.Sub(m.failureWindow) >= time.Minute {
		m.failureWindow = now
		m.failures = 0
	}
	if m.failures >= 30 {
		return "", DeviceView{}, ErrRateLimited
	}
	w := m.pairing
	if !m.config.Enabled || w == nil || w.redeemed != nil || !now.Before(w.expires) {
		m.failures++
		return "", DeviceView{}, ErrPairingInvalid
	}
	credential = strings.TrimSpace(credential)
	if !matches(credential, w.code) && !matches(credential, w.secret) {
		m.failures++
		if w.attempts--; w.attempts <= 0 {
			m.pairing = nil
		}
		return "", DeviceView{}, ErrPairingInvalid
	}
	if len(m.devices) >= MaxDevices {
		return "", DeviceView{}, ErrTooManyDevices
	}
	token := "bt_" + randomSecret()
	device := Device{ID: randomID(), Name: CleanDeviceName(deviceName), TokenHash: hashToken(token), CreatedAt: now.Unix(), LastSeenAt: now.Unix()}
	next := append(append([]Device{}, m.devices...), device)
	if err := m.persistDevices(next); err != nil {
		return "", DeviceView{}, errors.New("could not save the pairing")
	}
	m.devices = next
	view := device.view()
	w.redeemed, w.code, w.secret = &view, "", ""
	m.failures = 0
	return token, view, nil
}

// deviceByToken compares hashes in constant time against every device.
func (m *Manager) deviceByToken(token string) (Device, bool) {
	if !validToken(token) {
		return Device{}, false
	}
	hash, found := hashToken(token), -1
	for i, d := range m.devices {
		if matches(d.TokenHash, hash) && found < 0 {
			found = i
		}
	}
	if found < 0 {
		return Device{}, false
	}
	return m.devices[found], true
}

func (m *Manager) deviceByID(id string) (int, bool) {
	for i, d := range m.devices {
		if d.ID == id {
			return i, true
		}
	}
	return -1, false
}

// touch records last use at most once a minute; a failed write never blocks
// authentication.
func (m *Manager) touch(index int, now time.Time) {
	id := m.devices[index].ID
	if now.Sub(m.lastSeenWrite[id]) < lastSeenInterval {
		return
	}
	m.lastSeenWrite[id] = now
	next := append([]Device{}, m.devices...)
	next[index].LastSeenAt = now.Unix()
	if m.persistDevices(next) == nil {
		m.devices = next
	}
}

func (m *Manager) revokedChannel(id string) <-chan struct{} {
	ch, ok := m.revoked[id]
	if !ok {
		ch = make(chan struct{})
		m.revoked[id] = ch
	}
	return ch
}

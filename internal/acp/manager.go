// Package acp runs Google's official Antigravity agent (`antigravity acp`) as a
// BotsTeam Bot over the Agent Client Protocol.
//
// Boundary (see docs/design/antigravity-acp.md): BotsTeam uses the unmodified
// official binary for ACP and read-only usage checks. It never parses or
// refreshes tokens itself, calls Google APIs directly, or impersonates another
// client. It stops when the account reports a Terms of Service suspension.
package acp

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/safefile"
)

// ProviderID is the reserved provider of Bots executed by Antigravity ACP.
const ProviderID = core.ACPProviderID

// MinVersion is the oldest agy that serves non-allowlisted ACP clients.
const MinVersion = "1.5.1"

var ErrBusy = errors.New("Antigravity is running a task or account operation; wait for it to finish")
var ErrSuspended = errors.New(suspensionMessage + "; BotsTeam stopped using it. Submit Google's appeal, then clear the suspension in Settings → Providers → Antigravity")
var ErrNotInstalled = errors.New("Antigravity is not installed; install it in Settings → Providers → Antigravity")
var ErrNotSignedIn = errors.New("Antigravity is not signed in; sign in from Settings → Providers → Antigravity")
var ErrNoSessionToCompact = piruntime.ErrNothingToCompact

// Model is one model reported by agy's session/new.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type installRecord struct {
	Version string `json:"version"`
	Path    string `json:"path"`
	SHA512  string `json:"sha512"`
	Bytes   int64  `json:"bytes"`
}

type probeCache struct {
	NativeBrowser        *bool     `json:"native_browser,omitempty"`
	NativeBrowserVersion string    `json:"native_browser_version,omitempty"`
	SignedIn             *bool     `json:"signed_in,omitempty"`
	Account              string    `json:"account,omitempty"`
	Models               []Model   `json:"models"`
	CheckedAt            time.Time `json:"checked_at"`
	Error                string    `json:"error,omitempty"`
}

type suspension struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// Status is the JSON shown in Settings.
type Status struct {
	Capabilities       Capabilities   `json:"capabilities"`
	NativeBrowser      *bool          `json:"native_browser,omitempty"` // was /browser announced, not a Chrome check
	HeadlessError      string         `json:"headless_browser_error,omitempty"`
	Supported          bool           `json:"supported"`
	Installed          bool           `json:"installed"`
	Version            string         `json:"version,omitempty"`
	Install            *TaskState     `json:"install,omitempty"`
	Login              *TaskState     `json:"login,omitempty"`
	SignedIn           *bool          `json:"signed_in,omitempty"`
	Account            string         `json:"account,omitempty"`
	Models             []Model        `json:"models"`
	CheckedAt          *time.Time     `json:"checked_at,omitempty"`
	CheckError         string         `json:"check_error,omitempty"`
	Quota              *QuotaSnapshot `json:"quota,omitempty"`
	ACPQuotaRetry      bool           `json:"acp_quota_retry,omitempty"`
	Suspended          *suspension    `json:"suspended,omitempty"`
	Running            bool           `json:"running"`
	AccountMaintenance bool           `json:"account_maintenance,omitempty"` // exclusive lease; unlike a Run, blocks account selection
	// NeedsAccount: only isolated accounts may run and none is selected.
	NeedsAccount bool `json:"needs_account,omitempty"`
}

// TaskState is a long operation (install or sign-in) observed by polling.
type TaskState struct {
	State string `json:"state"` // running, done, failed, cancelled
	Phase string `json:"phase,omitempty"`
	URL   string `json:"url,omitempty"`
	Flow  string `json:"flow,omitempty"` // random login attempt, never an OAuth token
	Error string `json:"error,omitempty"`
}

// Manager owns the managed runtime under <data>/antigravity.
type Manager struct {
	dir                string
	hostOS             string   // empty means runtime.GOOS; tests exercise policy on other hosts
	owner              *Manager // non-nil on a handle bound to a specific account
	accountID, mounted string
	profileLayout      string      // immutable after publishing a managed account
	pool               accountPool // used only by the root
	isolation          isolationControl
	testIsolation      func() IsolationStatus // policy fixtures, never configured in production
	runtimeQuarantine  []func()               // live locks for processes whose cleanup could not be confirmed

	suspensionMu  sync.Mutex
	latch         *suspension   // in-memory record; fails closed even when the disk write fails
	latchLoaded   bool          // suspended.json read once; this process is its only writer
	suspendWake   chan struct{} // closed when this process records a suspension; wakes in-flight calls on every Run
	mu            sync.Mutex
	install       *TaskState
	login         *TaskState
	cancel        func()             // active login
	submit        func(string) error // one-shot stdin handoff to agy's active login
	vault         vaultUse           // on the chosen account handle, shared across its Runs
	rotationAfter time.Time          // provider-stated deadline; guarded by root pool.mu
	quotaFlight   *quotaFlight       // per account, guarded by root pool.mu
	quotaChanging bool               // identity mutation blocks new probes; guarded by root pool.mu
	quotaHidden   bool               // suppress stale disk data after invalidation; guarded by root pool.mu
	headlessMu    sync.Mutex         // root only: one headless-browser install at a time
	// manifestURL/downloadPrefix are fixed in production; tests override.
	manifestURL      string
	downloadPrefix   string
	pinnedURL        string // Windows preview's fixed official release; tests override
	executableName   string
	httpTimeout      time.Duration
	sessionTimeout   time.Duration
	progressTimeout  time.Duration
	testCommand      func(args ...string) *exec.Cmd        // tests: fake ACP agent
	testQuotaProcess func(*exec.Cmd) (quotaProcess, error) // tests: native cleanup outcomes
}

func NewManager(dataDir string) *Manager {
	dir, err := filepath.Abs(filepath.Join(dataDir, "antigravity"))
	if err != nil {
		dir = filepath.Join(dataDir, "antigravity")
	}
	m := &Manager{dir: dir, sessionTimeout: 8 * time.Second, progressTimeout: defaultProgressTimeout,
		manifestURL: manifestBase, downloadPrefix: downloadBase, pinnedURL: windowsCompatibleRelease.URL, executableName: executableName(), httpTimeout: 10 * time.Minute}
	m.recoverDeletedAccounts()
	return m
}

func (m *Manager) profileDir() string {
	profile, _ := accountProfilePaths(m.privateRoot(), m.ManagedNativeQuota())
	return profile
}
func (m *Manager) appDataDir() string {
	if m.ManagedNativeQuota() {
		return nativeQuotaAppDir
	}
	return acpAppDataDir
}
func (m *Manager) tempRoot() string { return filepath.Join(m.privateRoot(), "tmp") }

// Executable returns the verified managed agy, or ErrNotInstalled.
func (m *Manager) Executable() (string, string, error) {
	if m.owner != nil {
		return m.owner.Executable()
	}
	raw, err := os.ReadFile(filepath.Join(m.dir, "active.json"))
	if err != nil {
		return "", "", ErrNotInstalled
	}
	var rec installRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Path == "" || !versionPattern.MatchString(rec.Version) || !versionAtLeast(rec.Version, MinVersion) {
		return "", "", ErrNotInstalled
	}
	path := filepath.Join(m.dir, "versions", rec.Version, filepath.Base(rec.Path))
	if !filepath.IsAbs(path) || m.host() == "windows" && filepath.Base(path) != m.executableName {
		return "", "", ErrNotInstalled
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != rec.Bytes {
		return "", "", errors.New("the managed Antigravity runtime changed on disk; reinstall it in Settings → Providers → Antigravity")
	}
	return path, rec.Version, nil
}

// suspendSignal returns a channel closed by the next in-process suspension.
// Callers must take it before checking suspension() so a concurrent mark is
// never missed. Ordinary cancellation stays Run-local; only suspension fans out.
func (m *Manager) suspendSignal() <-chan struct{} {
	if m.owner != nil {
		return m.owner.suspendSignal()
	}
	m.suspensionMu.Lock()
	defer m.suspensionMu.Unlock()
	if m.suspendWake == nil {
		m.suspendWake = make(chan struct{})
	}
	return m.suspendWake
}

func (m *Manager) suspension() *suspension {
	if m.owner != nil {
		return m.owner.suspension()
	}
	m.suspensionMu.Lock()
	defer m.suspensionMu.Unlock()
	return m.suspensionLocked()
}

// The record is read from disk once per process (it is checked on every RPC);
// afterwards MarkSuspended and ClearSuspension keep memory and disk in step.
func (m *Manager) suspensionLocked() *suspension {
	if !m.latchLoaded {
		m.latchLoaded = true
		raw, err := os.ReadFile(filepath.Join(m.dir, "suspended.json"))
		if !errors.Is(err, os.ErrNotExist) {
			var s suspension
			if err != nil || json.Unmarshal(raw, &s) != nil {
				s = suspension{At: time.Now().UTC(), Reason: "unreadable suspension record"}
			}
			m.latch = &s
		}
	}
	if m.latch == nil {
		return nil
	}
	s := *m.latch
	return &s
}

func (m *Manager) suspend() error {
	if err := m.MarkSuspended(suspensionMessage); err != nil {
		return errors.Join(ErrSuspended, errors.New("could not save the suspension record; suspension remains active in this process"))
	}
	return ErrSuspended
}

// MarkSuspended persists a ToS suspension so no further session starts.
func (m *Manager) MarkSuspended(reason string) error {
	if m.owner != nil {
		return m.owner.MarkSuspended(reason)
	}
	m.suspensionMu.Lock()
	defer m.suspensionMu.Unlock()
	m.latch, m.latchLoaded = &suspension{At: time.Now().UTC(), Reason: bound(reason, 300)}, true
	if m.suspendWake != nil {
		close(m.suspendWake)
		m.suspendWake = nil // the next caller gets a fresh channel and sees the latch first
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(m.latch)
	return writeFileAtomic(filepath.Join(m.dir, "suspended.json"), raw)
}

// ClearSuspension is an explicit user action after an appeal.
func (m *Manager) ClearSuspension() error {
	if m.owner != nil {
		r := m.owner
		r.pool.mu.Lock()
		defer r.pool.mu.Unlock()
		l, err := r.listLocked()
		if err != nil {
			return err
		}
		if l.Active != m.accountID {
			return errAccountChanged
		}
		return r.ClearSuspension()
	}
	m.suspensionMu.Lock()
	defer m.suspensionMu.Unlock()
	err := os.Remove(filepath.Join(m.dir, "suspended.json"))
	if err == nil || errors.Is(err, os.ErrNotExist) {
		m.latch = nil
		return nil
	}
	return err
}

// Model and quota snapshots must be bounded private files, not links to a
// sibling account or a replacement between inspection and open.
func (h *Manager) readAccountCache(name string, maxSize int64) []byte {
	if h.managed() && !privateDir(h.dir) {
		return nil
	}
	path := filepath.Join(h.dir, name)
	st, err := os.Lstat(path)
	if err != nil || st.Size() > maxSize || !safefile.PrivateRegular(path, st) {
		return nil
	}
	root, err := os.OpenRoot(h.dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := safefile.OpenRegular(root, name)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || int64(len(raw)) > maxSize {
		return nil
	}
	return raw
}

func (m *Manager) readProbe() probeCache {
	var c probeCache
	if json.Unmarshal(m.readAccountCache("probe.json", 4<<20), &c) != nil {
		return probeCache{}
	}
	return c
}

func (m *Manager) writeProbe(c probeCache) {
	_ = os.MkdirAll(m.dir, 0o700)
	raw, _ := json.Marshal(c)
	_ = writeFileAtomic(filepath.Join(m.dir, "probe.json"), raw)
}

// Models returns the last models agy reported (no network).
func (m *Manager) Models() []Model {
	if m.owner == nil {
		h, e := m.activeHandle("", false)
		if e != nil {
			return nil
		}
		return h.Models()
	}
	if _, _, err := m.Executable(); err != nil || !m.accountPolicyReady() {
		return nil
	}
	return m.readProbe().Models
}

// HasNativeBrowser reports positive evidence from the last same-version probe.
func (m *Manager) HasNativeBrowser() bool {
	if m.owner == nil {
		h, e := m.activeHandle("", false)
		return e == nil && h.HasNativeBrowser()
	}
	_, version, err := m.Executable()
	if err != nil || m.suspension() != nil || !m.accountPolicyReady() {
		return false
	}
	p := m.readProbe()
	return p.NativeBrowserVersion == version && p.NativeBrowser != nil && *p.NativeBrowser
}

// AccountReady reports, from the last check only, that the account in use is
// signed in without a check or storage error and not suspended. It is the
// cheap part of Status for frequent polling (no browser prerequisites, models
// or install).
func (m *Manager) AccountReady() bool {
	if m.suspension() != nil {
		return false
	}
	r := m.root()
	r.pool.mu.Lock()
	if r.pool.blocked() != nil {
		r.pool.mu.Unlock()
		return false
	}
	l, err := r.listLocked()
	if err != nil {
		r.pool.mu.Unlock()
		return false
	}
	h := r.handleLocked(l.Active)
	if r.accountAdmissionLocked(h.accountID) != nil {
		r.pool.mu.Unlock()
		return false
	}
	r.pool.mu.Unlock()
	p := h.readProbe()
	return p.SignedIn != nil && *p.SignedIn && p.Error == ""
}

func (m *Manager) Status() Status {
	if m.owner == nil {
		h, e := m.activeHandle("", false)
		if e != nil {
			return Status{Capabilities: m.capabilities(false), Supported: platformTarget() != "", CheckError: e.Error(), Models: []Model{}}
		}
		return h.Status()
	}
	s := Status{Capabilities: m.capabilities(false), Supported: platformTarget() != "", Models: []Model{}}
	if _, version, err := m.Executable(); err == nil {
		s.Installed, s.Version = true, version
		s.HeadlessError = s.Capabilities.HeadlessReason
	}
	probe := m.readProbe()
	if m.sharedDisabled() {
		// Never report the IDE's shared Keychain sign-in as a usable account.
		probe, s.NeedsAccount = probeCache{}, true
	}
	if s.Installed {
		s.SignedIn, s.Account, s.CheckError = probe.SignedIn, probe.Account, probe.Error
		if probe.NativeBrowserVersion == s.Version {
			s.NativeBrowser = probe.NativeBrowser
		}
		if probe.Models != nil {
			s.Models = probe.Models
		}
		if !probe.CheckedAt.IsZero() {
			at := probe.CheckedAt
			s.CheckedAt = &at
		}
	}
	s.Suspended = m.suspension()
	r := m.root()
	r.mu.Lock()
	if r.install != nil {
		v := *r.install
		s.Install = &v
	}
	r.mu.Unlock()
	m.mu.Lock()
	if m.login != nil {
		copy := *m.login
		s.Login = &copy
	}
	m.mu.Unlock()
	r.pool.mu.Lock()
	if err := r.pool.blocked(); err != nil {
		s.CheckError = err.Error()
	}
	if m.managed() || (m.host() == "windows" && !r.pool.isolatedOnly && r.consentLocked()) {
		s.Quota = m.readQuotaLocked()
		s.ACPQuotaRetry = m.canRetryQuotaViaACP(s.Quota, s.Version)
	}
	s.Running = r.pool.users != 0
	s.AccountMaintenance = r.maintenanceLocked()
	r.pool.mu.Unlock()
	s.CheckError = piruntime.RedactDiagnostic(s.CheckError)
	s.HeadlessError = piruntime.RedactDiagnostic(s.HeadlessError)
	s.Capabilities.HeadlessReason = piruntime.RedactDiagnostic(s.Capabilities.HeadlessReason)
	if s.Install != nil {
		s.Install.Error = piruntime.RedactDiagnostic(s.Install.Error)
	}
	if s.Login != nil {
		s.Login.Error = piruntime.RedactDiagnostic(s.Login.Error)
	}
	return s
}

func writeFileAtomic(path string, data []byte) error {
	return safefile.WritePrivate(path, data)
}

func bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

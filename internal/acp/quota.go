package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"botsteam/internal/process"
)

const (
	MinQuotaVersion    = "1.5.22"
	quotaInterval      = 5 * time.Minute
	quotaDebounce      = 20 * time.Second
	quotaRetryDebounce = 3 * time.Second
	quotaTimeout       = 6 * time.Second
	quotaStdoutMax     = 256 << 10
	quotaCacheMax      = 512 << 10
)

func SupportsQuota(version string) bool { return versionAtLeast(version, MinQuotaVersion) }

type QuotaBucket struct {
	ID               string     `json:"id"`
	Name             string     `json:"name,omitempty"`
	Window           string     `json:"window,omitempty"`
	WindowMins       int        `json:"window_mins,omitempty"`
	RemainingPercent float64    `json:"remaining_percent"`
	Disabled         bool       `json:"disabled,omitempty"`
	ResetsAt         *time.Time `json:"resets_at,omitempty"`
	Description      string     `json:"description,omitempty"`
}

type QuotaGroup struct {
	Name    string        `json:"name"`
	Buckets []QuotaBucket `json:"buckets"`
}

// QuotaError contains only fixed classifications, never CLI diagnostics.
type QuotaError struct {
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
	Message    string `json:"message"`
}

// QuotaSnapshot keeps the last successful observation when a later probe fails.
// CheckedAt and Version refer to the displayed data; LastAttemptAt covers retries.
type QuotaSnapshot struct {
	Status        string       `json:"status"`
	ReasonCode    string       `json:"reason_code,omitempty"`
	Message       string       `json:"message,omitempty"`
	CheckedAt     time.Time    `json:"checked_at"`
	LastAttemptAt time.Time    `json:"last_attempt_at"`
	Version       string       `json:"version"`
	Groups        []QuotaGroup `json:"groups,omitempty"`
	LastError     *QuotaError  `json:"last_error,omitempty"`
	LastViaACP    bool         `json:"last_via_acp,omitempty"`
}

var (
	quotaOldRuntime            = QuotaError{"unsupported", "runtime_too_old", "Update Antigravity to " + MinQuotaVersion + " or newer to check subscription quota."}
	quotaSignedOut             = QuotaError{"unavailable", "not_signed_in", "Sign in to Antigravity to check subscription quota."}
	quotaNativeRuntimeOld      = QuotaError{"unsupported", "runtime_too_old", "Update Antigravity to " + minDarwinNativeQuotaVersion + " or newer to check this account's subscription quota."}
	quotaNativeProfileRequired = QuotaError{"unavailable", "native_profile_required", "This isolated login cannot yet be queried directly. Use the official Antigravity CLI with the same account."}
	quotaNetwork               = QuotaError{"error", "network", "Antigravity could not reach Google to check subscription quota."}
	quotaUnreadable            = QuotaError{"error", "unexpected_output", "Antigravity returned subscription quota in a format BotsTeam does not recognize."}
	quotaNotMetered            = QuotaError{"unavailable", "no_metered_quota", "Google reported no metered subscription quota for this account."}
	quotaFailed                = QuotaError{"error", "probe_failed", "Antigravity could not report subscription quota."}
	quotaTimedOut              = QuotaError{"error", "timeout", "The Antigravity subscription quota check timed out."}
	errQuotaCache              = errors.New("could not update the Antigravity subscription quota cache")
)

// parseQuotaUsage reports false for output it does not recognize. A recognized
// answer can still have no groups: some plans have no metered quota.
func parseQuotaUsage(raw []byte) ([]QuotaGroup, bool) {
	var usage struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID          string   `json:"id"`
						Name        string   `json:"name"`
						Description string   `json:"description"`
						Window      string   `json:"window"`
						Fraction    *float64 `json:"remaining_fraction"`
						Reset       string   `json:"reset_time"`
						Disabled    bool     `json:"disabled"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(raw, &usage) != nil || usage.Status != "SUCCESS" || usage.Command.Name != "usage" {
		return nil, false
	}
	var groups []QuotaGroup
	for _, g := range usage.Command.Data.Groups {
		group := QuotaGroup{Name: strings.TrimSpace(g.Name)}
		for _, b := range g.Buckets {
			if strings.TrimSpace(b.ID) == "" || (!b.Disabled && (b.Fraction == nil || *b.Fraction < 0 || *b.Fraction > 1)) {
				continue
			}
			bucket := QuotaBucket{ID: b.ID, Name: b.Name, Window: b.Window, Disabled: b.Disabled, Description: b.Description}
			switch bucket.Window {
			case "5h":
				bucket.WindowMins = 5 * 60
			case "weekly":
				bucket.WindowMins = 7 * 24 * 60
			}
			if !b.Disabled {
				bucket.RemainingPercent = *b.Fraction * 100
				if at, err := time.Parse(time.RFC3339, b.Reset); err == nil && at.Unix() > 0 {
					at = at.UTC()
					bucket.ResetsAt = &at
				}
			}
			group.Buckets = append(group.Buckets, bucket)
		}
		if len(group.Buckets) != 0 {
			if group.Name == "" { // the group name is optional in agy's output
				switch id := group.Buckets[0].ID; {
				case strings.HasPrefix(id, "gemini-"):
					group.Name = "Gemini Models"
				case strings.HasPrefix(id, "3p-"):
					group.Name = "Claude and GPT models"
				default:
					group.Name = "Antigravity"
				}
			}
			sort.SliceStable(group.Buckets, func(i, j int) bool {
				return quotaOrder(group.Buckets[i].Window, "5h", "weekly") < quotaOrder(group.Buckets[j].Window, "5h", "weekly")
			})
			groups = append(groups, group)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return quotaOrder(groups[i].Name, "Gemini Models", "Claude and GPT models") < quotaOrder(groups[j].Name, "Gemini Models", "Claude and GPT models")
	})
	return groups, true
}

func quotaOrder(value, first, second string) int {
	switch {
	case strings.EqualFold(value, first):
		return 0
	case strings.EqualFold(value, second):
		return 1
	default:
		return 2
	}
}

// The account pool lock serializes flight creation and cache publication with
// selection, consent and identity changes. No process or mount runs under it.
type quotaFlight struct {
	viaACP  bool
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  QuotaSnapshot
	err     error
}

func (h *Manager) quotaPath() string { return filepath.Join(h.dir, "quota.json") }

func (h *Manager) readQuotaLocked() *QuotaSnapshot {
	if h.quotaHidden {
		return nil
	}
	raw := h.readAccountCache("quota.json", quotaCacheMax)
	var cached QuotaSnapshot
	if json.Unmarshal(raw, &cached) != nil || cached.LastAttemptAt.IsZero() || cached.Status == "" {
		return nil
	}
	return &cached
}

func (h *Manager) writeQuotaLocked(s QuotaSnapshot) error {
	if h.managed() && !privateDir(h.dir) {
		return errQuotaCache
	}
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > quotaCacheMax || writeFileAtomic(h.quotaPath(), raw) != nil {
		return errQuotaCache
	}
	h.quotaHidden = false
	return nil
}

func (h *Manager) clearQuotaLocked() error {
	h.rotationAfter = time.Time{}
	h.quotaHidden = true
	if h.managed() && !privateDir(h.dir) {
		if _, err := os.Lstat(h.dir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errQuotaCache
	}
	err := os.Remove(h.quotaPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errQuotaCache
	}
	return nil
}

func quotaSnapshot(version string, groups []QuotaGroup, failure *QuotaError) QuotaSnapshot {
	at := time.Now().UTC()
	s := QuotaSnapshot{Status: "ok", Version: version, CheckedAt: at, LastAttemptAt: at, Groups: groups}
	if failure != nil {
		s.Status, s.ReasonCode, s.Message = failure.Status, failure.ReasonCode, failure.Message
	}
	return s
}

// RefreshQuota probes only the selected account, or joins that account's flight.
// A client disconnect stops the probe only if no other caller is waiting.
func (m *Manager) RefreshQuota(ctx context.Context, force bool) (QuotaSnapshot, error) {
	return m.RefreshNativeQuota(ctx, force)
}

// RefreshNativeQuota is the app boundary. Never read or copy an isolated OAuth
// file; older macOS accounts are linked for the official CLI (linkQuotaSignIn). The consented Windows default profile uses the official CLI directly.
func (m *Manager) RefreshNativeQuota(ctx context.Context, force bool) (QuotaSnapshot, error) {
	return m.refreshQuota(ctx, force, false)
}

func (m *Manager) RetryQuotaViaACP(ctx context.Context) (QuotaSnapshot, error) {
	return m.refreshQuota(ctx, true, true)
}

func (m *Manager) refreshQuota(ctx context.Context, force, viaACP bool) (QuotaSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return QuotaSnapshot{}, err
	}
	r := m.root()
	r.pool.mu.Lock()
	h, f, snapshot, err := m.startQuotaLocked(force, viaACP)
	r.pool.mu.Unlock()
	if f == nil {
		return snapshot, err
	}
	select {
	case <-f.done:
		return f.result, f.err
	case <-ctx.Done():
		r.pool.mu.Lock()
		f.waiters--
		if f.waiters == 0 && h.quotaFlight == f {
			f.cancel()
		}
		r.pool.mu.Unlock()
		return QuotaSnapshot{}, ctx.Err()
	}
}

func (m *Manager) startQuotaLocked(force, viaACP bool) (*Manager, *quotaFlight, QuotaSnapshot, error) {
	r := m.root()
	var empty QuotaSnapshot
	list, err := r.listLocked()
	if err != nil {
		return nil, nil, empty, err
	}
	if m.owner != nil && list.Active != m.accountID {
		return nil, nil, empty, errAccountChanged
	}
	h := r.handleLocked(list.Active)
	if !h.managed() {
		if r.host() != "windows" {
			return nil, nil, empty, ErrNoAccount // never use macOS shared Keychain for usage
		}
		if err = r.accountAdmissionLocked(h.accountID); err != nil {
			return nil, nil, empty, err
		}
	}
	if err = r.pool.blocked(); err != nil {
		return nil, nil, empty, err
	}
	if r.suspension() != nil {
		return nil, nil, empty, ErrSuspended
	}
	if r.maintenanceLocked() || h.quotaChanging {
		return nil, nil, empty, ErrBusy
	}
	path, version, err := r.Executable()
	if err != nil {
		return nil, nil, empty, err
	}
	if !SupportsQuota(version) {
		return nil, nil, quotaSnapshot(version, nil, &quotaOldRuntime), nil
	}
	if h.darwinNativeProfile() && !versionAtLeast(version, minDarwinNativeQuotaVersion) {
		return nil, nil, quotaSnapshot(version, nil, &quotaNativeRuntimeOld), nil
	}
	if h.managed() && !h.ManagedQuota() && r.pool.isolateUsage == nil {
		// Select and pin the policy under the same lock as quota admission.
		// Never let a concurrent account switch choose a legacy token path.
		return nil, nil, quotaSnapshot(version, nil, &quotaNativeProfileRequired), nil
	}
	if err = r.accountAdmissionLocked(h.accountID); err != nil {
		return nil, nil, empty, err
	}
	if f := h.quotaFlight; f != nil {
		if f.waiters == 0 || f.viaACP != viaACP {
			return nil, nil, empty, ErrBusy // previous flight is stopping
		}
		f.waiters++
		return h, f, empty, nil
	}
	cached := h.readQuotaLocked()
	budget := quotaTimeout
	if viaACP {
		if !h.canRetryQuotaViaACP(cached, version) {
			return nil, nil, empty, errors.New("ACP quota retry requires a failed CLI check on a supported isolated account")
		}
		budget = 12 * time.Second
	} else if cached != nil {
		interval := quotaInterval
		if force {
			interval = quotaDebounce
			reason := cached.ReasonCode
			if cached.LastError != nil {
				reason = cached.LastError.ReasonCode
			}
			if reason == quotaTimedOut.ReasonCode || reason == quotaNetwork.ReasonCode {
				interval = quotaRetryDebounce
			}
		}
		if time.Since(cached.LastAttemptAt) < interval {
			return nil, nil, *cached, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	f := &quotaFlight{done: make(chan struct{}), cancel: cancel, waiters: 1, viaACP: viaACP}
	h.quotaFlight = f
	go h.finishQuota(ctx, f, path, version)
	return h, f, empty, nil
}

func (h *Manager) finishQuota(ctx context.Context, f *quotaFlight, path, version string) {
	defer f.cancel()
	r := h.root()
	defer func() {
		r.pool.mu.Lock()
		defer r.pool.mu.Unlock()
		// Identity changes wait for both publication and lease release.
		h.quotaFlight = nil
		if h.quotaChanging {
			f.result, f.err = QuotaSnapshot{}, context.Canceled
		}
		close(f.done)
	}()
	leased, release, err := h.leaseAccountForRuntime(ctx, false)
	var groups []QuotaGroup
	var failure *QuotaError
	if err == nil {
		defer release() // publish while the vault's cross-process lease is still held
	}
	if err == nil && f.viaACP {
		groups, failure, err = leased.probeACPQuota(ctx)
	} else if err == nil {
		groups, failure, err = leased.probeQuota(ctx, path)
		// Only a fast network failure can be retried inside the original budget.
		// A CLI timeout must not start another full wait.
		if deadline, ok := ctx.Deadline(); ok && err == nil && failure == &quotaNetwork && time.Until(deadline) > quotaTimeout/2 {
			if current, checkErr := r.AccountForAction(h.accountID); checkErr == nil && current == h && ctx.Err() == nil {
				groups, failure, err = leased.probeQuota(ctx, path)
			}
		}
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	switch {
	case h.quotaChanging || errors.Is(ctx.Err(), context.Canceled):
		f.err = context.Canceled
		return
	case r.suspension() != nil:
		f.err = ErrSuspended
		return
	case err != nil && quotaAdmissionError(err):
		// An unconfirmed process tree still holds credentials and a lease,
		// even when the probe deadline caused us to stop it.
		f.err = err
		return
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		groups, failure = nil, &quotaTimedOut
	case err != nil:
		// Storage/mount failures are probe failures too. Retain a previous
		// success without copying native diagnostics into the quota cache.
		failure = &quotaFailed
	}
	// Selection can change during usage. Do not publish a late response,
	// even to the previous account's cache, after its scope has changed.
	list, readErr := r.listLocked()
	if readErr != nil {
		f.err = readErr
		return
	}
	if list.Active != h.accountID {
		f.err = errAccountChanged
		return
	}
	if err := r.accountAdmissionLocked(h.accountID); err != nil {
		f.err = err
		return
	}
	snapshot := quotaSnapshot(version, groups, failure)
	if failure != nil && failure != &quotaSignedOut {
		if cached := h.readQuotaLocked(); cached != nil && cached.Status == "ok" {
			cached.LastAttemptAt, cached.LastError = snapshot.LastAttemptAt, failure
			snapshot = *cached
		}
	}
	snapshot.LastViaACP = f.viaACP
	f.result, f.err = snapshot, h.writeQuotaLocked(snapshot)
}

func quotaAdmissionError(err error) bool {
	for _, denied := range []error{ErrBusy, ErrNoAccount, ErrNotInstalled, ErrSuspended, ErrLocalAccountConsent, ErrIsolationUnverified, errAccountChanged, errAccountStore, process.ErrCleanupUnknown} {
		if errors.Is(err, denied) {
			return true
		}
	}
	return false
}

// Cancel and join the selected account's flight before asking for an exclusive
// operation. Keep new quota probes out through the identity mutation itself.
// A nonempty id targets an explicit registry entry (delete or local consent).
func (m *Manager) quiesceQuota(ctx context.Context, id string) (*Manager, func(), error) {
	r := m.root()
	r.pool.mu.Lock()
	l, err := r.listLocked()
	if err != nil {
		r.pool.mu.Unlock()
		return nil, nil, err
	}
	if id == "" {
		id = l.Active
		if m.owner != nil && m.accountID != id {
			r.pool.mu.Unlock()
			return nil, nil, errAccountChanged
		}
	} else if !l.contains(id) {
		r.pool.mu.Unlock()
		return nil, nil, errors.New("unknown Antigravity account")
	}
	h := r.handleLocked(id)
	if h.quotaChanging {
		r.pool.mu.Unlock()
		return nil, nil, ErrBusy
	}
	h.quotaChanging = true
	f := h.quotaFlight
	if f != nil {
		f.cancel()
	}
	r.pool.mu.Unlock()
	resume := func() {
		r.pool.mu.Lock()
		h.quotaChanging = false
		r.pool.mu.Unlock()
	}
	if f != nil {
		select {
		case <-f.done:
		case <-ctx.Done():
			resume()
			return nil, nil, ctx.Err()
		}
	}
	return h, resume, nil
}

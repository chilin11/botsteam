package acp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Account is only a local label, never a Google identity or credential.
type Account struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ProfileLayout string `json:"profile_layout,omitempty"`
}
type accountList struct {
	Active string    `json:"active"`
	Items  []Account `json:"accounts"`
}

func (l accountList) contains(id string) bool { return l.account(id).ID != "" }

func (l accountList) account(id string) Account {
	for _, a := range l.Items {
		if a.ID == id {
			return a
		}
	}
	return Account{}
}

const localAccount = "local"

var accountIDPattern = regexp.MustCompile(`^a-[a-f0-9]{32}$`)
var errAccountChanged = errors.New("Antigravity account selection changed; reload settings before continuing")
var errAccountStore = errors.New("unreadable Antigravity account registry; no account was selected")

type accountPool struct {
	mu             sync.Mutex
	handles        map[string]*Manager
	storageErr     error
	detachRetries  int  // vaults still closing in the background; the last one clears storageErr
	cleanupPending int  // unconfirmed process trees retain the account vault and block new admission
	users          int  // reservations, including process startup and teardown
	exclusive      bool // account maintenance never overlaps any Run
	// Injectable platform boundaries for tests.
	openVault           func(string) (string, func() error, error)
	removeVault         func(string) error
	isolate             func(*exec.Cmd, string) error
	isolateUsage        func(*exec.Cmd, string, string) error
	legacyLayoutFixture bool // old account fixtures do not enroll into the new layout
	// isolatedOnly: production never uses the shared Keychain (IDE) sign-in.
	isolatedOnly bool
	// sessionAccount: account each engine session opened on, read by rotation.
	sessionAccount map[string]string
}

// ErrNoAccount: isolated-only mode with no Google account selected.
var ErrNoAccount = errors.New("add a Google account in Settings → Providers → Antigravity first")

// RequireIsolatedAccounts makes every Antigravity launch use an isolated
// account. The shared local (IDE Keychain) sign-in is hidden and never run.
func (m *Manager) RequireIsolatedAccounts() {
	r := m.root()
	r.pool.mu.Lock()
	r.pool.isolatedOnly = true
	r.pool.mu.Unlock()
}

func (m *Manager) sharedDisabled() bool {
	if m.managed() {
		return false
	}
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	return r.pool.isolatedOnly || r.host() == "windows" && !r.consentLocked()
}

func (m *Manager) root() *Manager {
	if m.owner != nil {
		return m.owner
	}
	return m
}
func (m *Manager) listLocked() (accountList, error) {
	var list accountList
	b, err := os.ReadFile(filepath.Join(m.dir, "accounts.json"))
	if errors.Is(err, os.ErrNotExist) {
		return accountList{Active: localAccount, Items: []Account{{ID: localAccount, Name: "Local"}}}, nil
	}
	if err != nil || len(b) > 32768 || json.Unmarshal(b, &list) != nil || len(list.Items) == 0 || len(list.Items) > 32 || list.Items[0].ID != localAccount {
		return accountList{}, errAccountStore
	}
	seen := map[string]bool{}
	for i, a := range list.Items {
		if (i != 0 && !accountIDPattern.MatchString(a.ID)) || seen[a.ID] || !validAccountName(a.Name) ||
			(a.ProfileLayout != "" && (i == 0 || a.ProfileLayout != windowsNativeProfileLayout && a.ProfileLayout != darwinNativeProfileLayout)) {
			return accountList{}, errAccountStore
		}
		seen[a.ID] = true
	}
	if !seen[list.Active] {
		return accountList{}, errAccountStore
	}
	return list, nil
}
func validAccountName(n string) bool {
	return n != "" && strings.TrimSpace(n) == n && utf8.RuneCountInString(n) <= 48 && strings.IndexFunc(n, unicode.IsControl) < 0
}
func (m *Manager) saveAccounts(l accountList) error {
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.dir, "accounts.json"), b)
}
func (m *Manager) Accounts() ([]Account, string, error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	l, e := r.listLocked()
	return l.Items, l.Active, e
}

// AccountSummary exposes only cached observations. It never starts agy or mounts a vault.
type AccountSummary struct {
	Account
	Isolated  bool           `json:"isolated"`
	SignedIn  *bool          `json:"signed_in,omitempty"`
	Email     string         `json:"email,omitempty"`
	CheckedAt *time.Time     `json:"checked_at,omitempty"`
	Quota     *QuotaSnapshot `json:"quota,omitempty"`
}

func (m *Manager) AccountSummaries() ([]AccountSummary, string, error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	l, e := r.listLocked()
	if e != nil {
		return nil, "", e
	}
	out := make([]AccountSummary, 0, len(l.Items))
	for _, a := range l.Items {
		if a.ID == localAccount && r.pool.isolatedOnly {
			continue
		}
		h := r.handleLocked(a.ID)
		s := AccountSummary{Account: a, Isolated: h.managed()}
		var p probeCache
		if h.managed() || r.host() != "windows" || r.consentLocked() {
			p = h.readProbe()
			if h.managed() || r.host() == "windows" {
				s.Quota = h.readQuotaLocked()
			}
		}
		if !p.CheckedAt.IsZero() {
			at := p.CheckedAt
			s.SignedIn, s.CheckedAt = p.SignedIn, &at
			if p.SignedIn != nil && *p.SignedIn {
				s.Email = p.Account
			}
		}
		out = append(out, s)
	}
	return out, l.Active, nil
}
func (m *Manager) CreateAccount(name string) (Account, error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if r.host() == "windows" && (r.pool.users != 0 || r.maintenanceLocked()) {
		return Account{}, ErrBusy
	}
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return Account{}, err
	}
	defer unlock()
	l, err := r.listLocked()
	if err != nil {
		return Account{}, err
	}
	a, err := r.appendAccountLocked(&l, name)
	if err != nil {
		return Account{}, err
	}
	return a, r.saveAccounts(l)
}

func (r *Manager) appendAccountLocked(l *accountList, name string) (Account, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" && r.pool.openVault == nil {
		return Account{}, errNoIsolatedAccounts
	}
	if r.host() == "windows" && r.isolationStatus() != isolationReady {
		return Account{}, ErrIsolationUnverified
	}
	name = strings.TrimSpace(name)
	if name == "" { // the Google address replaces this label once signed in
		for n := len(l.Items); name == ""; n++ {
			name = fmt.Sprintf("Google %d", n)
			for _, a := range l.Items {
				if strings.EqualFold(a.Name, name) {
					name = ""
				}
			}
		}
	}
	if !validAccountName(name) {
		return Account{}, errors.New("enter an account label of 1–48 characters")
	}
	if len(l.Items) >= 32 {
		return Account{}, errors.New("Antigravity account limit reached")
	}
	for _, a := range l.Items {
		if strings.EqualFold(a.Name, name) {
			return Account{}, errors.New("account label already exists")
		}
	}
	var id [16]byte
	if _, e := rand.Read(id[:]); e != nil {
		return Account{}, e
	}
	a := Account{ID: "a-" + hex.EncodeToString(id[:]), Name: name}
	if !r.pool.legacyLayoutFixture {
		a.ProfileLayout = r.newNativeProfileLayout()
	}
	l.Items = append(l.Items, a)
	return a, nil
}
func (m *Manager) SelectAccount(id string) error {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return err
	}
	defer unlock()
	l, e := r.listLocked()
	if e != nil {
		return e
	}
	if r.pool.storageErr != nil {
		return r.pool.storageErr
	}
	for _, a := range l.Items {
		if a.ID == id {
			if r.host() == "windows" {
				if err := r.accountAdmissionLocked(id); err != nil {
					return err
				}
			}
			if l.Active == id {
				return nil
			}
			if r.maintenanceLocked() { // Runs keep their original account
				return ErrBusy
			}
			l.Active = id
			return r.saveAccounts(l)
		}
	}
	return errors.New("unknown Antigravity account")
}
func (r *Manager) handleLocked(id string) *Manager {
	if h := r.pool.handles[id]; h != nil {
		return h
	}
	if r.pool.handles == nil {
		r.pool.handles = make(map[string]*Manager)
	}
	dir := r.dir
	if id != localAccount {
		dir = filepath.Join(dir, "accounts", id)
	}
	var layout string
	if id != localAccount {
		if list, err := r.listLocked(); err == nil {
			layout = list.account(id).ProfileLayout
		}
	}
	h := &Manager{dir: dir, owner: r, accountID: id, profileLayout: layout}
	r.pool.handles[id] = h
	return h
}
func (m *Manager) activeHandle(expected string, check bool) (*Manager, error) {
	r := m.root()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	l, e := r.listLocked()
	if e != nil {
		return nil, e
	}
	if check && l.Active != expected {
		return nil, errAccountChanged
	}
	return r.handleLocked(l.Active), nil
}
func (m *Manager) AccountForAction(expected string) (*Manager, error) {
	if expected == "" {
		expected = localAccount
	}
	return m.activeHandle(expected, true)
}
func (m *Manager) managed() bool { return m.accountID != "" && m.accountID != localAccount }
func (m *Manager) privateRoot() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mounted != "" {
		return m.mounted
	}
	return m.dir
}
func (m *Manager) protect(cmd *exec.Cmd) error {
	if !m.managed() {
		return nil
	}
	m.mu.Lock()
	home := m.mounted
	m.mu.Unlock()
	if home == "" {
		return errors.New("Antigravity account storage is not mounted")
	}
	fn := m.root().pool.isolate
	if fn == nil {
		if m.darwinNativeProfile() {
			if err := m.darwinNativeRuntimeReady(); err != nil {
				return err
			}
			fn = protectDarwinNativeAccount
		} else {
			fn = isolateAccountCommand
		}
	}
	return fn(cmd, home)
}

// NewAccountAndLogin adds an isolated account, selects it and starts the
// official OAuth sign-in. No label is typed: the Google address is shown once
// agy reports it. A sign-in that cannot start leaves no empty account behind.
func (m *Manager) NewAccountAndLogin() error {
	r := m.root()
	r.pool.mu.Lock()
	release, err := r.reserveAccountLocked(true)
	if err != nil {
		r.pool.mu.Unlock()
		return err
	}
	h, previous, unmount, err := r.publishNewLoginAccountLocked()
	r.pool.mu.Unlock()
	if err != nil {
		release()
		return err
	}
	if unmount == nil {
		unmount, err = h.useVault(context.Background())
	}
	if err == nil {
		if h.suspension() != nil {
			err = ErrSuspended
		} else if err = h.startLoginLeased(func() { unmount(); release() }); err == nil {
			return nil
		}
		unmount()
	}
	r.pool.mu.Lock()
	rollback := r.rollbackNewAccountLocked(h, previous)
	r.pool.mu.Unlock()
	release()
	return errors.Join(err, rollback)
}

func (r *Manager) publishNewLoginAccountLocked() (*Manager, string, func(), error) {
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return nil, "", nil, err
	}
	defer unlock()
	list, err := r.listLocked()
	if err != nil {
		return nil, "", nil, err
	}
	previous := list.Active
	a, err := r.appendAccountLocked(&list, "")
	if err != nil {
		return nil, "", nil, err
	}
	if err = r.runtimeReady(); err != nil {
		return nil, "", nil, err
	}
	h := r.handleLocked(a.ID)
	h.profileLayout = a.ProfileLayout // this account is not yet in the registry
	unmount, err := h.prepareNewAccountVault()
	if err != nil {
		delete(r.pool.handles, a.ID)
		return nil, "", nil, err // selection has not been published
	}
	list.Active = a.ID
	if err = r.saveAccounts(list); err != nil {
		if unmount != nil {
			unmount()
			err = errors.Join(err, r.deleteVaultAndCommit(h.dir, func() error { return nil }))
		}
		delete(r.pool.handles, a.ID)
		return nil, "", nil, err
	}
	return h, previous, unmount, nil
}

func (r *Manager) rollbackNewAccountLocked(h *Manager, previous string) error {
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return err
	}
	defer unlock()
	l, err := r.listLocked()
	if err != nil {
		return err
	}
	for i, a := range l.Items {
		if a.ID != h.accountID {
			continue
		}
		l.Items = append(l.Items[:i], l.Items[i+1:]...)
		if l.Active == a.ID {
			l.Active = localAccount
			if l.contains(previous) {
				l.Active = previous
			}
		}
		commit := func() error { return r.saveAccounts(l) }
		if _, statErr := os.Lstat(h.dir); errors.Is(statErr, os.ErrNotExist) {
			err = commit() // no storage to remove or to weaken ACL checks for
		} else {
			err = r.deleteVaultAndCommit(h.dir, commit)
		}
		if err != nil {
			return err
		}
		break
	}
	delete(r.pool.handles, h.accountID)
	return nil
}

// DeleteAccount removes an isolated account: its encrypted HOME (sign-in and
// native sessions), cached status and Keychain disk key. Cancel this account's
// quota check first; other Antigravity Runs or maintenance still block deletion.
func (m *Manager) DeleteAccount(id string) error {
	r := m.root()
	if id == localAccount || !accountIDPattern.MatchString(id) {
		return errors.New("unknown Antigravity account")
	}
	_, resume, err := r.quiesceQuota(context.Background(), id)
	if err != nil {
		return err
	}
	defer resume()
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	unlock, err := r.lockAccountRegistry()
	if err != nil {
		return err
	}
	defer unlock()
	l, e := r.listLocked()
	if e != nil {
		return e
	}
	if r.pool.storageErr != nil {
		return r.pool.storageErr
	}
	idx := -1
	for i, a := range l.Items {
		if a.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return errors.New("unknown Antigravity account")
	}
	if r.pool.users != 0 || r.maintenanceLocked() {
		return ErrBusy
	}
	l.Items = append(l.Items[:idx], l.Items[idx+1:]...)
	if l.Active == id {
		l.Active = localAccount
		if len(l.Items) > 1 {
			l.Active = l.Items[1].ID
		}
	}
	if err := r.deleteVaultAndCommit(filepath.Join(r.dir, "accounts", id), func() error { return r.saveAccounts(l) }); err != nil {
		return err
	}
	delete(r.pool.handles, id)
	return nil
}

func (r *Manager) deleteVaultAndCommit(dir string, commit func() error) error {
	if remove := r.pool.removeVault; remove != nil {
		if err := remove(dir); err != nil {
			return err
		}
		return commit()
	}
	return deleteAccountVaultLocked(dir, commit)
}

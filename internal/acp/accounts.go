package acp

import (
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
	ID   string `json:"id"`
	Name string `json:"name"`
}
type accountList struct {
	Active string    `json:"active"`
	Items  []Account `json:"accounts"`
}

const localAccount = "local"

var accountIDPattern = regexp.MustCompile(`^a-[a-f0-9]{32}$`)
var errAccountChanged = errors.New("Antigravity account selection changed; reload settings before continuing")
var errAccountStore = errors.New("unreadable Antigravity account registry; no account was selected")

type accountPool struct {
	mu         sync.Mutex
	handles    map[string]*Manager
	storageErr error
	users      int  // reservations, including process startup and teardown
	exclusive  bool // account maintenance never overlaps any Run
	// Injectable boundaries for tests; production never reads Google's credential.
	openVault   func(string) (string, func() error, error)
	removeVault func(string) error
	isolate     func(*exec.Cmd, string) error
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
	return r.pool.isolatedOnly || r.localDefaultOnly() && !r.consentLocked()
}

func (m *Manager) root() *Manager {
	if m.owner != nil {
		return m.owner
	}
	return m
}
func (m *Manager) listLocked() (accountList, error) {
	if m.localDefaultOnly() {
		return accountList{Active: localAccount, Items: []Account{{localAccount, "Local"}}}, nil
	}
	var list accountList
	b, err := os.ReadFile(filepath.Join(m.dir, "accounts.json"))
	if errors.Is(err, os.ErrNotExist) {
		return accountList{Active: localAccount, Items: []Account{{localAccount, "Local"}}}, nil
	}
	if err != nil || len(b) > 32768 || json.Unmarshal(b, &list) != nil || len(list.Items) == 0 || len(list.Items) > 32 || list.Items[0].ID != localAccount {
		return accountList{}, errAccountStore
	}
	seen := map[string]bool{}
	for i, a := range list.Items {
		if (i != 0 && !accountIDPattern.MatchString(a.ID)) || seen[a.ID] || !validAccountName(a.Name) {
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

// AccountSummary is the last check result per account, read from each
// account's own probe cache. It never starts agy or mounts a vault.
type AccountSummary struct {
	Account
	Isolated  bool       `json:"isolated"`
	SignedIn  *bool      `json:"signed_in,omitempty"`
	Email     string     `json:"email,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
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
		if !r.localDefaultOnly() || r.consentLocked() {
			p = h.readProbe()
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
	if r.localDefaultOnly() {
		return Account{}, errNoIsolatedAccounts
	}
	name = strings.TrimSpace(name)
	if runtime.GOOS != "darwin" && r.pool.openVault == nil {
		return Account{}, errors.New("isolated Antigravity accounts require macOS")
	}
	l, e := r.listLocked()
	if e != nil {
		return Account{}, e
	}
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
	if _, e = rand.Read(id[:]); e != nil {
		return Account{}, e
	}
	a := Account{"a-" + hex.EncodeToString(id[:]), name}
	l.Items = append(l.Items, a)
	return a, r.saveAccounts(l)
}
func (m *Manager) SelectAccount(id string) error {
	r := m.root()
	if r.localDefaultOnly() {
		return errNoIsolatedAccounts
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	l, e := r.listLocked()
	if e != nil {
		return e
	}
	if l.Active == id {
		return nil
	}
	if r.pool.storageErr != nil {
		return r.pool.storageErr
	}
	if r.pool.exclusive { // Runs keep their account; only maintenance blocks a switch
		return ErrBusy
	}
	for _, a := range l.Items {
		if a.ID == id {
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
	h := &Manager{dir: dir, owner: r, accountID: id}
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
		fn = isolateAccountCommand
	}
	return fn(cmd, home)
}

// NewAccountAndLogin adds an isolated account, selects it and starts the
// official OAuth sign-in. No label is typed: the Google address is shown once
// agy reports it. A sign-in that cannot start leaves no empty account behind.
func (m *Manager) NewAccountAndLogin() error {
	r := m.root()
	if r.localDefaultOnly() {
		return errNoIsolatedAccounts
	}
	r.pool.mu.Lock()
	storageErr, busy := r.pool.storageErr, r.pool.users != 0
	r.pool.mu.Unlock()
	if storageErr != nil {
		return storageErr
	}
	if m.suspension() != nil {
		return ErrSuspended
	}
	if busy {
		return ErrBusy
	}
	if err := m.runtimeReady(); err != nil {
		return err
	}
	_, previous, err := m.Accounts()
	if err != nil {
		return err
	}
	a, err := m.CreateAccount("")
	if err != nil {
		return err
	}
	if err = m.SelectAccount(a.ID); err == nil {
		err = m.StartLogin()
	}
	if err != nil && m.DeleteAccount(a.ID) == nil {
		_ = m.SelectAccount(previous)
	}
	return err
}

// DeleteAccount removes an isolated account: its encrypted HOME (sign-in and
// native sessions), cached status and Keychain disk key. Never while any
// Antigravity session, sign-in or check is running.
func (m *Manager) DeleteAccount(id string) error {
	r := m.root()
	if r.localDefaultOnly() {
		return errNoIsolatedAccounts
	}
	r.pool.mu.Lock()
	defer r.pool.mu.Unlock()
	if id == localAccount || !accountIDPattern.MatchString(id) {
		return errors.New("unknown Antigravity account")
	}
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
	if r.pool.users != 0 {
		return ErrBusy
	}
	remove := r.pool.removeVault
	if remove == nil {
		remove = removeAccountVault
	}
	if err := remove(filepath.Join(r.dir, "accounts", id)); err != nil {
		return err
	}
	l.Items = append(l.Items[:idx], l.Items[idx+1:]...)
	if l.Active == id {
		l.Active = localAccount
		if len(l.Items) > 1 {
			l.Active = l.Items[1].ID
		}
	}
	delete(r.pool.handles, id)
	return r.saveAccounts(l)
}

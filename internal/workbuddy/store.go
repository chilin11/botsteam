// Package workbuddy manages browser-authorized WorkBuddy accounts in an explicit,
// dedicated directory. A single BotsTeam process owns that directory.
package workbuddy

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"botsteam/internal/safefile"
)

type Model struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int    `json:"contextWindow"`
	MaxTokens     int    `json:"maxTokens"`
	Reasoning     bool   `json:"reasoning"`
	Credits       string `json:"credits,omitempty"`
}
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type View struct {
	Accounts []Account `json:"accounts"`
	Active   string    `json:"active"`
	Rotate   bool      `json:"rotate"`
	Pending  bool      `json:"pending"`
}

// Credential is for a trusted run builder, not a UI or log response. The run
// client must not follow redirects carrying credentials.
type Credential struct {
	BaseURL     string
	AccessToken string            `json:"-"`
	Headers     map[string]string `json:"-"`
	store       *store
	accountID   string
	expires     int64
}
type account struct {
	Account
	UID, Enterprise, Access, Refresh string
	Expires                          int64
	Models                           []Model
}
type document struct {
	Accounts []account
	Active   string
	Rotate   bool
	Last     map[string]string `json:",omitempty"` // last successful reservation per model
}

func (d *document) find(id string) *account {
	for i := range d.Accounts {
		if d.Accounts[i].ID == id {
			return &d.Accounts[i]
		}
	}
	return nil
}

type login struct {
	state   string
	until   time.Time
	polling bool
}
type flight struct {
	done chan struct{}
	a    account
	err  error
}
type store struct {
	sync.Mutex  // disk transactions, pending login and refresh reservations
	dir, region string
	pending     *login
	flights     map[string]*flight
}

var stores sync.Map
var (
	errStore   = errors.New("workbuddy: cannot access private account store")
	errAccount = errors.New("workbuddy: account not found")
	errChanged = errors.New("workbuddy: account changed; try again")
)

func get(dir, region string) (*store, error) {
	if region != "cn" && region != "global" {
		return nil, errors.New("workbuddy: invalid region")
	}
	if strings.TrimSpace(dir) == "" || filepath.Clean(dir) == "." {
		return nil, errStore
	}
	abs, err := filepath.Abs(dir)
	if err != nil || filepath.Dir(abs) == abs {
		return nil, errStore
	}
	key := filepath.Join(abs, region+".json")
	v, _ := stores.LoadOrStore(key, &store{dir: abs, region: region, flights: map[string]*flight{}})
	return v.(*store), nil
}

const maxStore = 8 << 20

func (s *store) file() string { return filepath.Join(s.dir, s.region+".json") }
func (s *store) load() (document, error) {
	var d document
	info, err := os.Lstat(s.dir)
	if os.IsNotExist(err) {
		return d, nil
	}
	if err != nil || !info.IsDir() {
		return d, errStore
	}
	info, err = os.Lstat(s.file())
	if os.IsNotExist(err) {
		return d, nil
	}
	if err != nil || !safefile.PrivateRegular(s.file(), info) || info.Size() > maxStore {
		return d, errStore
	}
	if safefile.CheckPrivateDir(s.dir) != nil {
		return d, errStore
	}
	f, err := os.Open(s.file())
	if err != nil {
		return d, errStore
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxStore+1))
	if err != nil || len(b) > maxStore || json.Unmarshal(b, &d) != nil {
		return document{}, errStore
	}
	return d, nil
}
func (s *store) save(d document) error {
	b, err := json.Marshal(d)
	if err != nil || len(b) > maxStore {
		return errStore
	}
	if os.MkdirAll(filepath.Dir(s.dir), 0700) != nil {
		return errStore
	}
	if runtime.GOOS != "windows" {
		// Keep the existing POSIX initialization behavior for a real leaf.
		// An existing credential file has already been validated by load.
		if st, err := os.Lstat(s.dir); err == nil && st.IsDir() && st.Mode().Perm()&0077 != 0 {
			if os.Chmod(s.dir, 0700) != nil {
				return errStore
			}
		}
	}
	if safefile.EnsurePrivateDir(s.dir) != nil || safefile.WritePrivate(s.file(), b) != nil {
		return errStore
	}
	return nil
}
func (s *store) currentLogin() *login {
	if s.pending != nil && !time.Now().Before(s.pending.until) {
		s.pending = nil
	}
	return s.pending
}
func State(dir, region string) (View, error) {
	s, e := get(dir, region)
	if e != nil {
		return View{}, e
	}
	s.Lock()
	defer s.Unlock()
	d, e := s.load()
	if e != nil {
		return View{}, e
	}
	v := View{Accounts: []Account{}, Active: d.Active, Rotate: d.Rotate, Pending: s.currentLogin() != nil}
	for _, a := range d.Accounts {
		v.Accounts = append(v.Accounts, a.Account)
	}
	return v, nil
}
func mutate(dir, region string, fn func(*document) error) error {
	s, e := get(dir, region)
	if e != nil {
		return e
	}
	s.Lock()
	defer s.Unlock()
	d, e := s.load()
	if e != nil {
		return e
	}
	if e = fn(&d); e != nil {
		return e
	}
	return s.save(d)
}
func Select(dir, region, id string) error {
	return mutate(dir, region, func(d *document) error {
		if d.find(id) == nil {
			return errAccount
		}
		d.Active = id
		d.Last = nil
		return nil
	})
}
func Remove(dir, region, id string) error {
	return mutate(dir, region, func(d *document) error {
		if d.find(id) == nil {
			return errAccount
		}
		d.Accounts = slices.DeleteFunc(d.Accounts, func(a account) bool { return a.ID == id })
		if d.Active == id {
			d.Active = ""
			if len(d.Accounts) > 0 {
				d.Active = d.Accounts[0].ID
			}
		}
		for model, last := range d.Last {
			if last == id {
				delete(d.Last, model)
			}
		}
		return nil
	})
}
func Rotation(dir, region string, enabled bool) error {
	return mutate(dir, region, func(d *document) error {
		if d.Rotate != enabled {
			d.Last = nil
		}
		d.Rotate = enabled
		return nil
	})
}
func models(d document) []Model {
	out := []Model{}
	seen := map[string]bool{}
	for _, a := range d.Accounts {
		if a.ID != d.Active && !d.Rotate {
			continue
		}
		for _, m := range a.Models {
			if !seen[m.ID] {
				out = append(out, m)
				seen[m.ID] = true
			}
		}
	}
	return out
}
func Models(dir, region string) ([]Model, error) {
	s, e := get(dir, region)
	if e != nil {
		return nil, e
	}
	s.Lock()
	defer s.Unlock()
	d, e := s.load()
	if e != nil {
		return nil, e
	}
	return models(d), nil
}

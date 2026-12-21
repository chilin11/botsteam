package runlog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

var ErrUnavailable = errors.New("run log unavailable")

type Owner struct{ RunID, ProjectID, ConversationID, EmployeeID, TaskID string }

type Manager struct {
	mu     sync.Mutex
	base   string
	runs   map[string]*Run
	total  int
	closed bool
	write  func(*os.File, []byte) error
}

type Run struct {
	manager     *Manager
	ctx         context.Context
	owner       Owner
	revoked     atomic.Bool
	mu          sync.Mutex
	parent, dir *os.Root
	name        string
	used        int
	jobs        map[string]Report
	files       map[string]*entry
}

type entry struct {
	f      *os.File
	name   string
	size   int
	digest [32]byte
}

func randomID() string { var id [24]byte; rand.Read(id[:]); return hex.EncodeToString(id[:]) }

// base must be an existing host-private data directory, not a workspace.
func NewManager(base string) *Manager {
	return &Manager{base: base, runs: make(map[string]*Run), write: func(f *os.File, p []byte) error {
		if _, err := f.Write(p); err != nil {
			return err
		}
		return f.Sync()
	}}
}

// Register takes the original Run lifetime, not a tool request context.
func (m *Manager) Register(ctx context.Context, o Owner) *Run {
	if ctx == nil || ctx.Done() == nil || ctx.Err() != nil || o.RunID == "" || o.ProjectID == "" || o.TaskID == "" || o.EmployeeID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	if r := m.runs[o.RunID]; r != nil {
		if r.owner == o && r.active() {
			return r
		}
		return nil
	}
	if len(m.runs) >= 256 {
		return nil
	}
	r := &Run{manager: m, ctx: ctx, owner: o, jobs: map[string]Report{}, files: map[string]*entry{}}
	m.runs[o.RunID] = r
	context.AfterFunc(ctx, func() { m.RevokeRun(o.RunID) })
	return r
}
func (r *Run) active() bool { return r != nil && !r.revoked.Load() && r.ctx.Err() == nil }

func (r *Run) openDir() bool {
	if r.dir != nil {
		return true
	}
	base := r.manager.base
	if !filepath.IsAbs(base) || r.parent != nil {
		return false
	}
	st, err := logLstat(base)
	if err != nil || !st.IsDir() {
		return false
	}
	parent, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	if actual, err := parent.Stat("."); err != nil || !os.SameFile(st, actual) {
		parent.Close()
		return false
	}
	name := "run-log-" + randomID()
	if makeLogDir(parent, name) != nil {
		parent.Close()
		return false
	}
	r.parent, r.name = parent, name
	st, err = parent.Lstat(name)
	if err != nil || !st.IsDir() || !privateLogPath(parent, name, st) {
		return false
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return false
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(st, actual) {
		dir.Close()
		return false
	}
	r.dir = dir
	return true
}

func (m *Manager) reserve(n int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n > 0 && (m.closed || m.total+n > TotalLimit) {
		return false
	}
	m.total += n
	return true
}

// Save runs only after draining stdout. No disk errors can affect the command.
func (r *Run) Save(jobID string, log Log) Report {
	result := log.Report
	result.LogRef = ""
	if !result.Truncated {
		return result
	}
	result.Complete = false
	if !r.active() || jobID == "" {
		return result
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active() || len(r.jobs) >= 128 {
		return result
	}
	if _, exists := r.jobs[jobID]; exists {
		return result
	}
	if log.Complete && len(log.data) == result.Bytes && len(log.data) <= FileLimit && r.used+len(log.data) <= RunLimit && r.openDir() && r.manager.reserve(len(log.data)) {
		result.LogRef = r.spill(log.data)
		result.Complete = result.LogRef != ""
	}
	if !r.active() {
		result.LogRef = ""
		result.Complete = false
		return result
	}
	r.jobs[jobID] = result
	return result
}
func (r *Run) spill(data []byte) string {
	name := randomID()
	f, err := r.dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		n := len(data)
		st, err := f.Stat()
		if err == nil && st.Mode().IsRegular() && privateLogPath(r.dir, name, st) && r.manager.write(f, data) == nil {
			ref := Prefix + randomID()
			r.files[ref] = &entry{f, name, n, sha256.Sum256(data)}
			r.used += n
			return ref
		}
		f.Close()
		if r.dir.Remove(name) != nil {
			r.files[name] = &entry{name: name, size: len(data)}
			r.used += len(data)
			return ""
		}
	}
	r.manager.reserve(-len(data))
	return ""
}
func (m *Manager) lookup(o Owner) *Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[o.RunID]
	if m.closed || !r.active() || r.owner != o {
		return nil
	}
	return r
}
func (m *Manager) Report(o Owner, jobID string) (Report, bool) {
	r := m.lookup(o)
	if r == nil {
		return Report{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	report, ok := r.jobs[jobID]
	if !r.active() {
		return Report{}, false
	}
	return report, ok
}

func (r *Run) load(ref string) ([]byte, error) {
	e := r.files[ref]
	if !r.active() || e == nil || e.f == nil {
		return nil, ErrUnavailable
	}
	parentInfo, err := r.parent.Lstat(r.name)
	if err != nil || !parentInfo.IsDir() || !privateLogPath(r.parent, r.name, parentInfo) {
		return nil, ErrUnavailable
	}
	current, err := r.dir.Stat(".")
	if err != nil || !os.SameFile(parentInfo, current) {
		return nil, ErrUnavailable
	}
	st, err := r.dir.Lstat(e.name)
	if err != nil || !st.Mode().IsRegular() || !privateLogPath(r.dir, e.name, st) || st.Size() != int64(e.size) {
		return nil, ErrUnavailable
	}
	pinned, err := e.f.Stat()
	if err != nil || !os.SameFile(st, pinned) {
		return nil, ErrUnavailable
	}
	data := make([]byte, e.size)
	if _, err = io.ReadFull(io.NewSectionReader(e.f, 0, int64(e.size)), data); err != nil || sha256.Sum256(data) != e.digest {
		return nil, ErrUnavailable
	}
	return data, nil
}

// Revocation closes admission before joining in-flight I/O. Failed removals
// remain tracked for a later retry; an active context cannot reopen a revoked Run.
func (m *Manager) RevokeRun(id string) error {
	m.mu.Lock()
	r := m.runs[id]
	if r != nil {
		r.revoked.Store(true)
	}
	m.mu.Unlock()
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.jobs)
	for ref, e := range r.files {
		if e.f != nil {
			e.f.Close()
			e.f = nil
		}
		if err := r.dir.Remove(e.name); err != nil && !os.IsNotExist(err) {
			continue
		}
		r.used -= e.size
		delete(r.files, ref)
		m.mu.Lock()
		m.total -= e.size
		m.mu.Unlock()
	}
	if len(r.files) > 0 {
		return ErrUnavailable
	}
	if r.dir != nil {
		r.dir.Close()
		r.dir = nil
	}
	if r.parent != nil {
		if err := r.parent.Remove(r.name); err != nil && !os.IsNotExist(err) {
			return ErrUnavailable
		}
		r.parent.Close()
		r.parent = nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if (m.closed || r.ctx.Err() != nil) && m.runs[id] == r {
		delete(m.runs, id)
	}
	return nil
}
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	ids := make([]string, 0, len(m.runs))
	for id := range m.runs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var err error
	for _, id := range ids {
		err = errors.Join(err, m.RevokeRun(id))
	}
	return err
}

// Origin is for host-side authorization only; callers never supply a job ID.
func (m *Manager) Origin(o Owner, ref string) string {
	r := m.lookup(o)
	if r == nil || ref == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active() {
		for id, report := range r.jobs {
			if report.LogRef == ref {
				return id
			}
		}
	}
	return ""
}

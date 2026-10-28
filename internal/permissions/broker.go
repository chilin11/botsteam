// Package permissions binds one-shot approvals to live, server-created runs.
// It is an application authorization boundary, not an OS sandbox.
package permissions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var ErrDenied = errors.New("permission denied")
var ErrInactive = errors.New("run is no longer active")

var capabilities = map[string]bool{
	"file_read": true, "file_write": true, "shell": true, "network": true,
	"browser_read": true, "browser_control": true, "computer_observe": true,
	"computer_control": true, "plugin_execute": true,
}

func ValidCapability(s string) bool { return capabilities[s] }

// Run identity is supplied by Go, never by the model or a plugin.
type Run struct {
	RunID      string          `json:"run_id"`
	TaskID     string          `json:"task_id"`
	ProjectID  string          `json:"project_id"`
	EmployeeID string          `json:"employee_id"`
	Root       string          `json:"-"`
	Context    context.Context `json:"-"`
}
type Request struct {
	ID         string    `json:"id"`
	RunID      string    `json:"run_id"`
	TaskID     string    `json:"task_id"`
	ProjectID  string    `json:"project_id"`
	EmployeeID string    `json:"employee_id"`
	Capability string    `json:"capability"`
	Resource   string    `json:"resource"`
	Reason     string    `json:"reason"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}
type entry struct {
	request  Request
	decision chan bool
}
type lease struct {
	runID string
	gate  chan struct{}
}

type Broker struct {
	mu       sync.Mutex
	runs     map[string]Run
	requests map[string]*entry
	gates    map[string]chan struct{}
	leases   map[string]lease
	ttl      time.Duration
	audit    func(Request)
}

func New(ttl time.Duration, audit func(Request)) *Broker {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &Broker{runs: map[string]Run{}, requests: map[string]*entry{}, gates: map[string]chan struct{}{}, leases: map[string]lease{}, ttl: ttl, audit: audit}
}
func randomID() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (b *Broker) Register(ctx context.Context, run Run) (string, func()) {
	token := randomID()
	run.Context = ctx
	b.mu.Lock()
	b.runs[token] = run
	b.mu.Unlock()
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.runs, token)
			var changed []Request
			for _, e := range b.requests {
				if e.request.RunID == run.RunID && e.request.Status == "pending" {
					e.request.Status = "cancelled"
					e.decision <- false
					changed = append(changed, e.request)
				}
			}
			for id, l := range b.leases {
				if l.runID == run.RunID {
					<-l.gate
					delete(b.leases, id)
				}
			}
			b.mu.Unlock()
			for _, r := range changed {
				b.record(r)
			}
		})
	}
	go func() { <-ctx.Done(); cleanup() }()
	return token, cleanup
}
func (b *Broker) Lookup(token string) (Run, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	run, ok := b.runs[token]
	if !ok || (run.Context != nil && run.Context.Err() != nil) {
		return Run{}, ErrInactive
	}
	return run, nil
}
func (b *Broker) activeLocked(run Run) bool {
	for _, r := range b.runs {
		if r.RunID == run.RunID && (r.Context == nil || r.Context.Err() == nil) {
			return true
		}
	}
	return false
}

// Begin serializes side-effecting tool calls across all runs of the same project.
// The lease lasts until the matching tool_result (or run cancellation), not approval alone.
func (b *Broker) Begin(ctx context.Context, run Run, callID string) error {
	if callID == "" || len(callID) > 256 {
		return errors.New("tool call ID required")
	}
	key := run.RunID + ":" + callID
	b.mu.Lock()
	if !b.activeLocked(run) {
		b.mu.Unlock()
		return ErrInactive
	}
	if _, exists := b.leases[key]; exists {
		b.mu.Unlock()
		return errors.New("duplicate tool call")
	}
	gate := b.gates[run.ProjectID]
	if gate == nil {
		gate = make(chan struct{}, 1)
		b.gates[run.ProjectID] = gate
	}
	b.mu.Unlock()
	var runDone <-chan struct{}
	if run.Context != nil {
		runDone = run.Context.Done()
	}
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-runDone:
		return ErrInactive
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.activeLocked(run) {
		<-gate
		return ErrInactive
	}
	if _, exists := b.leases[key]; exists {
		<-gate
		return errors.New("duplicate tool call")
	}
	b.leases[key] = lease{runID: run.RunID, gate: gate}
	return nil
}
func (b *Broker) Release(run Run, callID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := run.RunID + ":" + callID
	if l, ok := b.leases[key]; ok {
		<-l.gate
		delete(b.leases, key)
	}
}
func (b *Broker) Ask(ctx context.Context, run Run, capability, resource, reason string) error {
	if !ValidCapability(capability) {
		return fmt.Errorf("unknown capability %q", capability)
	}
	if len(resource) > 8192 || len(reason) > 8192 {
		return errors.New("permission description too long")
	}
	now := time.Now().UTC()
	e := &entry{request: Request{ID: randomID(), RunID: run.RunID, TaskID: run.TaskID, ProjectID: run.ProjectID, EmployeeID: run.EmployeeID, Capability: capability, Resource: resource, Reason: reason, Status: "pending", CreatedAt: now, ExpiresAt: now.Add(b.ttl)}, decision: make(chan bool, 1)}
	b.mu.Lock()
	if !b.activeLocked(run) {
		b.mu.Unlock()
		return ErrInactive
	}
	// Keep the in-memory inbox bounded; durable decisions go to the event audit.
	if len(b.requests) >= 512 {
		for id, old := range b.requests {
			if old.request.Status != "pending" {
				delete(b.requests, id)
			}
		}
		if len(b.requests) >= 512 {
			b.mu.Unlock()
			return errors.New("too many pending approvals")
		}
	}
	b.requests[e.request.ID] = e
	pending := e.request
	b.mu.Unlock()
	b.record(pending)
	timer := time.NewTimer(b.ttl)
	defer timer.Stop()
	status := "denied"
	allow := false
	var runDone <-chan struct{}
	if run.Context != nil {
		runDone = run.Context.Done()
	}
	select {
	case allow = <-e.decision:
		if allow {
			status = "allowed"
		}
	case <-ctx.Done():
		status = "cancelled"
	case <-runDone:
		status = "cancelled"
	case <-timer.C:
		status = "expired"
	}
	b.mu.Lock()
	// Cancellation/expiry wins over an approved but no-longer-live run.
	if !b.activeLocked(run) || ctx.Err() != nil {
		allow = false
		status = "cancelled"
	}
	if e.request.Status == "cancelled" {
		allow = false
		status = "cancelled"
	}
	e.request.Status = status
	final := e.request
	b.mu.Unlock()
	b.record(final)
	if !allow {
		return fmt.Errorf("%w: %s (%s)", ErrDenied, capability, status)
	}
	return nil
}
func (b *Broker) Resolve(id string, allow bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.requests[id]
	if !ok {
		return errors.New("approval not found")
	}
	if e.request.Status != "pending" {
		return errors.New("approval already resolved")
	}
	live := false
	for _, r := range b.runs {
		if r.RunID == e.request.RunID && (r.Context == nil || r.Context.Err() == nil) {
			live = true
			break
		}
	}
	if !live || !time.Now().Before(e.request.ExpiresAt) {
		return ErrInactive
	}
	if allow {
		e.request.Status = "allowed"
	} else {
		e.request.Status = "denied"
	}
	e.decision <- allow
	return nil
}
func (b *Broker) List(projectID string) []Request {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Request, 0)
	for _, e := range b.requests {
		if projectID == "" || e.request.ProjectID == projectID {
			out = append(out, e.request)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}
func (b *Broker) record(r Request) {
	if b.audit != nil {
		b.audit(r)
	}
}

// SafeText bounds diagnostic text rather than recording complete file contents.
func SafeText(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Package credentialhost is a volatile, non-replaying desktop vault bridge.
// Neither secrets nor prompt answers are events, model results or SQLite data.
package credentialhost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("secure desktop credential storage unavailable")
var ErrCancelled = errors.New("credential input cancelled")

type Scope struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	HostKey  string `json:"hostKey"`
	Kind     string `json:"kind"`
	Identity string `json:"identity,omitempty"`
}

func (s Scope) valid() bool {
	if strings.TrimSpace(s.Host) == "" || s.User == "" || s.HostKey == "" || s.Port < 1 || s.Port > 65535 {
		return false
	}
	if s.Kind != "ssh-password" && s.Kind != "sudo-password" && s.Kind != "ssh-key-passphrase" {
		return false
	}
	if s.Kind == "ssh-key-passphrase" && s.Identity == "" {
		return false
	}
	for _, v := range []string{s.Host, s.User, s.HostKey, s.Identity} {
		if len(v) > 4096 || strings.ContainsAny(v, "\x00\r\n") {
			return false
		}
	}
	return true
}
func (s Scope) key() Scope     { s.Host = strings.ToLower(strings.TrimSpace(s.Host)); return s }
func (s Scope) account() Scope { s = s.key(); s.HostKey = ""; s.Kind = ""; s.Identity = ""; return s }
func id() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func ValidSecret(s string) bool { return len(s) > 0 && len(s) <= 65536 && !strings.ContainsRune(s, 0) }

type Command struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Scope  Scope  `json:"scope"`
	Secret string `json:"secret,omitempty"`
}
type Result struct {
	ID     string `json:"id"`
	Secret string `json:"secret,omitempty"`
	OK     bool   `json:"ok"`
}
type request struct {
	command   Command
	delivered bool
	reply     chan Result
	ctx       context.Context
}
type Prompt struct {
	ID        string `json:"id"`
	Scope     Scope  `json:"scope"`
	TaskID    string `json:"task_id"`
	RunID     string `json:"run_id"`
	ProjectID string `json:"project_id"`
	Command   string `json:"command"`
	Rejected  bool   `json:"rejected"`
}
type input struct {
	prompt Prompt
	reply  chan string
	ctx    context.Context
}
type Host struct {
	mu         sync.Mutex
	operations chan struct{} // context-aware serialization with account deletion
	requests   map[string]*request
	prompts    map[string]*input
	memory     map[Scope]string
	revisions  map[Scope]uint64
	blocked    map[Scope]bool
	heartbeat  time.Time
	wake       chan struct{}
}

func New() *Host {
	return &Host{requests: map[string]*request{}, prompts: map[string]*input{}, memory: map[Scope]string{}, revisions: map[Scope]uint64{}, blocked: map[Scope]bool{}, wake: make(chan struct{}, 1), operations: make(chan struct{}, 1)}
}
func (h *Host) acquire(ctx context.Context) error {
	select {
	case h.operations <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-h.operations
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (h *Host) call(ctx context.Context, action string, scope Scope, secret string) (Result, error) {
	if !scope.valid() {
		return Result{}, errors.New("invalid credential scope")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	h.mu.Lock()
	if time.Since(h.heartbeat) > 25*time.Second || len(h.requests) >= 64 {
		h.mu.Unlock()
		return Result{}, ErrUnavailable
	}
	r := &request{command: Command{ID: id(), Action: action, Scope: scope, Secret: secret}, reply: make(chan Result, 1), ctx: ctx}
	h.requests[r.command.ID] = r
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
	defer func() {
		h.mu.Lock()
		delete(h.requests, r.command.ID)
		r.command.Secret = ""
		select {
		case <-r.reply:
		default:
		}
		h.mu.Unlock()
	}()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case out := <-r.reply:
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if !out.OK {
			return Result{}, ErrUnavailable
		}
		return out, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-timer.C:
		return Result{}, ErrUnavailable
	}
}
func (h *Host) Poll(ctx context.Context) *Command {
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		h.mu.Lock()
		h.heartbeat = time.Now()
		for _, r := range h.requests {
			if !r.delivered && r.ctx.Err() == nil {
				r.delivered = true
				c := r.command
				r.command.Secret = ""
				h.mu.Unlock()
				return &c
			}
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return nil
		case <-h.wake:
		}
	}
}
func (h *Host) Complete(out Result) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.requests[out.ID]
	if r == nil || !r.delivered || r.ctx.Err() != nil || len(out.Secret) > 65536 || strings.ContainsRune(out.Secret, 0) {
		return false
	}
	delete(h.requests, out.ID)
	r.reply <- out
	return true
}
func (h *Host) Revision(s Scope) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revisions[s.account()]
}
func (h *Host) Get(ctx context.Context, s Scope) (string, error) {
	if !s.valid() {
		return "", errors.New("invalid credential scope")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	s = s.key()
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-h.operations }()
	h.mu.Lock()
	v, blocked := h.memory[s], h.blocked[s.account()]
	h.mu.Unlock()
	if blocked {
		return "", nil
	}
	if v != "" {
		return v, nil
	}
	out, err := h.call(ctx, "get", s, "")
	if err != nil {
		return "", err
	}
	return out.Secret, nil
}
func (h *Host) Put(ctx context.Context, s Scope, v string) string {
	return h.PutAt(ctx, s, v, h.Revision(s))
}

// An authentication started before Forget cannot silently restore credentials.
func (h *Host) PutAt(ctx context.Context, s Scope, v string, revision uint64) string {
	if !s.valid() || !ValidSecret(v) || ctx.Err() != nil {
		return "unavailable"
	}
	s = s.key()
	if err := h.acquire(ctx); err != nil {
		return "unavailable"
	}
	defer func() { <-h.operations }()
	h.mu.Lock()
	if h.revisions[s.account()] != revision {
		h.mu.Unlock()
		return "forgotten"
	}
	if len(h.memory) >= 256 {
		for key := range h.memory {
			delete(h.memory, key)
			break
		}
	}
	h.memory[s] = v
	delete(h.blocked, s.account())
	h.mu.Unlock()
	if _, err := h.call(ctx, "set", s, v); err != nil {
		return "session"
	}
	return "saved"
}
func (h *Host) Delete(ctx context.Context, s Scope) error {
	if !s.valid() {
		return errors.New("invalid credential scope")
	}
	s = s.key()
	if err := h.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-h.operations }()
	h.mu.Lock()
	delete(h.memory, s)
	h.revisions[s.account()]++
	h.mu.Unlock()
	_, err := h.call(ctx, "delete", s, "")
	return err
}
func (h *Host) ForgetAccount(ctx context.Context, s Scope) error {
	if !s.valid() {
		return errors.New("invalid credential scope")
	}
	s = s.key()
	if err := h.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-h.operations }()
	h.mu.Lock()
	account := s.account()
	h.revisions[account]++
	h.blocked[account] = true
	for key := range h.memory {
		if key.account() == account {
			delete(h.memory, key)
		}
	}
	for key, p := range h.prompts {
		if p.prompt.Scope.account() == account {
			p.reply <- ""
			delete(h.prompts, key)
		}
	}
	h.mu.Unlock()
	_, err := h.call(ctx, "forget", s, "")
	return err
}
func (h *Host) Ask(ctx context.Context, p Prompt) (string, error) {
	if !p.Scope.valid() || p.RunID == "" || len(p.Command) > 65536 {
		return "", errors.New("invalid credential input request")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	p.ID = id()
	r := &input{prompt: p, reply: make(chan string, 1), ctx: ctx}
	h.mu.Lock()
	if len(h.prompts) >= 32 {
		h.mu.Unlock()
		return "", errors.New("too many credential prompts")
	}
	h.prompts[p.ID] = r
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.prompts, p.ID)
		select {
		case <-r.reply:
		default:
		}
		h.mu.Unlock()
	}()
	select {
	case v := <-r.reply:
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if v == "" {
			return "", ErrCancelled
		}
		return v, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (h *Host) Pending() []Prompt {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []Prompt{}
	for _, p := range h.prompts {
		if p.ctx.Err() == nil {
			out = append(out, p.prompt)
		}
	}
	return out
}
func (h *Host) Answer(id, secret string, cancel bool) bool {
	if !cancel && (!ValidSecret(secret) || strings.ContainsAny(secret, "\r\n") || len(secret) > 1024) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.prompts[id]
	if p == nil || p.ctx.Err() != nil {
		return false
	}
	if cancel {
		secret = ""
	}
	p.reply <- secret
	delete(h.prompts, id)
	return true
}

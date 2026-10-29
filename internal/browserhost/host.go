// Package browserhost is the bounded, ephemeral Go <-> Electron main bridge.
// It owns no browser engine and never persists commands, page data or host secrets.
package browserhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

const (
	MaxPending     = 32
	MaxResultBytes = 8 << 20
	CommandTimeout = 30 * time.Second
	PollTimeout    = 20 * time.Second
	HostLease      = 2 * time.Second // grace between polls; a pending long poll remains online
)

var (
	ErrUnavailable = errors.New("Browser host is not online; open the Electron app and retry")
	ErrBusy        = errors.New("Browser host queue or poll is busy")
	ErrUnknown     = errors.New("Browser command expired or already completed")
	ErrHost        = errors.New("Browser host could not complete the action; no successful operation is confirmed")
)

type Command struct {
	ID    string `json:"id"`
	Scope string `json:"scope"`
	Input
	DeadlineMS int64 `json:"deadline_ms"`
}
type State struct {
	Scope        string `json:"scope"`
	URL          string `json:"url"`
	Title        string `json:"title"`
	CanGoBack    bool   `json:"can_go_back"`
	CanGoForward bool   `json:"can_go_forward"`
}
type outcome struct {
	result json.RawMessage
	err    error
}
type pending struct {
	command Command
	done    chan outcome
	ctx     context.Context
}
type Host struct {
	mu          sync.Mutex
	tokenHash   [32]byte
	configured  bool
	polling     bool
	lastPoll    time.Time
	queue       []*pending
	pending     map[string]*pending
	activeID    string
	activeUntil time.Time
	changed     chan struct{}
	states      map[string]State
}

// Consume the launch secret before Pi/plugins inherit the Go environment.
func NewFromEnv() *Host {
	token := os.Getenv("BOTSTEAM_BROWSER_HOST_TOKEN")
	_ = os.Unsetenv("BOTSTEAM_BROWSER_HOST_TOKEN")
	return New(token)
}

// New accepts a dedicated, unpredictable host token, never a UI/login/run token.
func New(token string) *Host {
	return &Host{tokenHash: sha256.Sum256([]byte(token)), configured: len(token) >= 32 && len(token) <= 256,
		pending: map[string]*pending{}, states: map[string]State{}, changed: make(chan struct{})}
}
func (h *Host) Authenticate(token string) bool {
	if h == nil {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(h.tokenHash[:], sum[:]) == 1 && h.configured
}
func (h *Host) onlineLocked() bool {
	return h.configured && (h.polling || time.Since(h.lastPoll) < HostLease || h.activeID != "" && time.Now().Before(h.activeUntil))
}
func (h *Host) Available() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.onlineLocked()
}
func (h *Host) notifyLocked() { close(h.changed); h.changed = make(chan struct{}) }

// Heartbeat authenticates startup readiness without consuming or long-polling a command.
func (h *Host) Heartbeat() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastPoll = time.Now()
}
func (h *Host) State(scope string) *State {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.states[scope]
	if !ok {
		return nil
	}
	return &s
}
func (h *Host) SetState(s State) error {
	if !ValidScope(s.Scope) || len(s.URL) > 4096 || len(s.Title) > 1024 || ValidateURL(s.URL) != nil {
		return errors.New("invalid Browser state")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.states[s.Scope]; !ok && len(h.states) >= 128 {
		for k := range h.states {
			delete(h.states, k)
			break
		}
	}
	h.states[s.Scope] = s
	return nil
}

// Execute enqueues once. A delivered command is NEVER retried, including on
// timeout, lost poll responses or cancellation. Electron enforces deadline_ms.
func (h *Host) Execute(ctx context.Context, scope string, input Input) (json.RawMessage, error) {
	if h == nil {
		return nil, ErrUnavailable
	}
	if !ValidScope(scope) {
		return nil, errors.New("invalid Browser scope")
	}
	if err := input.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	p := &pending{command: Command{ID: hex.EncodeToString(b[:]), Scope: scope, Input: input, DeadlineMS: deadline.UnixMilli()}, done: make(chan outcome, 1), ctx: ctx}
	h.mu.Lock()
	if !h.onlineLocked() {
		h.mu.Unlock()
		return nil, ErrUnavailable
	}
	if len(h.pending) >= MaxPending {
		h.mu.Unlock()
		return nil, ErrBusy
	}
	h.pending[p.command.ID] = p
	h.queue = append(h.queue, p)
	h.notifyLocked()
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.pending, p.command.ID)
		for i, q := range h.queue {
			if q == p {
				copy(h.queue[i:], h.queue[i+1:])
				h.queue[len(h.queue)-1] = nil
				h.queue = h.queue[:len(h.queue)-1]
				break
			}
		}
		// Keep the delivery gate until its result/deadline, even if its caller left.
		h.notifyLocked()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-p.done:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out.result, out.err
	}
}

// Poll permits one outstanding poll and one delivered command globally.
func (h *Host) Poll(ctx context.Context) (*Command, error) {
	if h == nil || !h.configured {
		return nil, ErrUnavailable
	}
	h.mu.Lock()
	if h.polling {
		h.mu.Unlock()
		return nil, ErrBusy
	}
	h.polling = true
	h.lastPoll = time.Now()
	h.mu.Unlock()
	defer func() { h.mu.Lock(); h.polling = false; h.lastPoll = time.Now(); h.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, PollTimeout)
	defer cancel()
	for {
		if ctx.Err() != nil {
			return nil, nil
		}
		h.mu.Lock()
		now := time.Now()
		if h.activeID != "" && !now.Before(h.activeUntil) {
			h.activeID = ""
		}
		if h.activeID == "" {
			for len(h.queue) > 0 {
				p := h.queue[0]
				h.queue[0] = nil
				h.queue = h.queue[1:]
				if h.pending[p.command.ID] != p || p.ctx.Err() != nil || p.command.DeadlineMS <= now.UnixMilli() {
					continue
				}
				h.activeID = p.command.ID
				h.activeUntil = time.UnixMilli(p.command.DeadlineMS)
				command := p.command
				h.mu.Unlock()
				return &command, nil
			}
		}
		changed := h.changed
		wait := PollTimeout
		if h.activeID != "" {
			wait = time.Until(h.activeUntil)
		}
		h.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Complete never reflects host-provided error strings (which may contain page
// text, expressions, credentials or transport headers) into events or logs.
func (h *Host) Complete(id string, result json.RawMessage, hostError string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pending[id]
	if h.activeID != id || id == "" {
		return ErrUnknown
	}
	if p == nil || time.Now().UnixMilli() >= p.command.DeadlineMS {
		h.activeID = ""
		h.notifyLocked()
		return ErrUnknown
	}
	var err error
	if hostError != "" {
		err = ErrHost
	} else {
		err = validateResult(p.command.Input, result)
	}
	h.activeID = ""
	delete(h.pending, id)
	h.notifyLocked()
	p.done <- outcome{result: append(json.RawMessage(nil), result...), err: err}
	return nil
}

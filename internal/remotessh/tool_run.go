package remotessh

import (
	"bytes"
	"context"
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

	"botsteam/internal/process"
	"botsteam/internal/runlog"
)

// runHandlePattern bounds a tool session's Run handle.
var runHandlePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// startAck is the helper's tool-session identity; stop receipts must match it.
type startAck struct {
	Supervisor string `json:"supervisor"`
	Boot       string `json:"boot"`
	Creation   string `json:"creation"`
}

// ToolRunRequest deliberately has no environment, Provider, prompt or model.
// The agent and its credentials stay in the local application.
type ToolRunRequest struct {
	RunHandle string       `json:"run_handle"`
	RunNonce  string       `json:"run_nonce"`
	Workspace WorkspaceRef `json:"workspace"`
}
type ShellRequest struct {
	Capture       bool   `json:"shell_log_v1,omitempty"`
	WaitMS        int    `json:"wait_ms,omitempty"`
	Prompt        int    `json:"prompt,omitempty"`
	Authenticated bool   `json:"authenticated,omitempty"`
	Nonce         string `json:"nonce"`
	CallID        string `json:"call_id"`
	Command       string `json:"command"`
	Timeout       int    `json:"timeout"`
	Sudo          bool   `json:"sudo,omitempty"`
}
type ShellResult struct {
	Summary         runlog.Report `json:"summary,omitzero"`
	LogUnavailable  bool          `json:"log_unavailable,omitempty"`
	Busy            bool          `json:"wait_busy,omitempty"`
	Done            bool          `json:"done"`
	Output          string        `json:"output"`
	ExitCode        int           `json:"exit_code"`
	Truncated       bool          `json:"truncated"`
	OmittedBytes    int64         `json:"omitted_bytes,omitempty"` // absent for complete output and older helpers
	Cleanup         string        `json:"cleanup"`
	PasswordPrompt  int           `json:"password_prompt,omitempty"`
	Authenticated   bool          `json:"authenticated,omitempty"`
	CredentialState string        `json:"credential_state,omitempty"`
}

type shellJob struct {
	deadline time.Time
	sup      *process.Supervisor
	output   shellOutput
	done     chan struct{}
	result   ShellResult
	auth     *sudoAuth
	// cancel stops this one command (shell_cancel) without closing the
	// tool session, e.g. when codemode cancels calls still running after a
	// sibling call failed.
	cancel     chan struct{}
	cancelOnce sync.Once
}
type helperToolRun struct {
	logOwner  runlog.Owner
	logs      *runlog.Run
	mu        sync.Mutex
	server    *helperServer
	request   ToolRunRequest
	ack       startAck
	workspace *FileWorkspace
	dir       string
	ctx       context.Context
	cancel    context.CancelFunc
	jobs      map[string]*shellJob
	queries   map[string]*queryJob
	closed    bool
	receipt   *CleanupReceipt
}

func (s *helperServer) beginTools(req ToolRunRequest) (*helperToolRun, error) {
	if !runHandlePattern.MatchString(req.RunHandle) || len(req.RunNonce) != 48 {
		return nil, ErrNotStarted
	}
	for _, c := range req.RunNonce {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return nil, ErrNotStarted
		}
	}
	if _, err := s.readReceipt(req.RunHandle, req.RunNonce, s.epoch); err == nil {
		return nil, ErrNotStarted
	}
	w, err := s.workspace(req.Workspace)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotStarted, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolRuns == nil {
		s.toolRuns = map[string]*helperToolRun{}
	}
	if s.toolRuns[req.RunHandle] != nil || len(s.toolRuns) >= 128 {
		return nil, ErrNotStarted
	}
	dir, err := os.MkdirTemp(s.path, "tools-*")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotStarted, err)
	}
	life, cancel := context.WithCancel(s.peer.ctx)
	// This identity fences a tool-session, not a fabricated OS process identity.
	// Every actual Shell has its own native supervisor; stop joins all of them.
	r := &helperToolRun{server: s, request: req, workspace: w, dir: dir, ctx: life, cancel: cancel, jobs: map[string]*shellJob{}, ack: startAck{Supervisor: s.instance + ":tools:" + randomID(), Boot: "tool-session", Creation: randomID()}}
	if s.logs == nil {
		s.logs = runlog.NewManager(s.path)
	}
	if s.waits == nil {
		s.waits = make(chan struct{}, 8)
	}
	r.logOwner = runlog.Owner{RunID: req.RunNonce, ProjectID: req.Workspace.RootIdentity, TaskID: req.RunHandle, EmployeeID: r.ack.Supervisor, ConversationID: req.Workspace.AuthorityID}
	r.logs = s.logs.Register(life, r.logOwner)
	s.toolRuns[req.RunHandle] = r
	go func() {
		<-life.Done()
		ctx, done := context.WithTimeout(context.Background(), 4*time.Second)
		defer done()
		_, _ = r.stop(ctx)
	}()
	return r, nil
}
func (r *helperToolRun) startShell(req ShellRequest) error {
	if req.Nonce != r.request.RunNonce || req.CallID == "" || len(req.CallID) > 128 || len(req.Command) == 0 || len(req.Command) > 64*1024 || strings.ContainsRune(req.Command, 0) || req.Timeout < 1 || req.Timeout > 21600 {
		return errors.New("invalid bounded Shell request")
	}
	if runtime.GOOS == "windows" {
		return ErrUnsupported
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return ErrOffline
	}
	if r.jobs[req.CallID] != nil || len(r.jobs) >= 256 {
		return errors.New("Shell call reused or bound exceeded; not replayed")
	}
	// Re-open and compare the native root before starting a command. Shell is an
	// approved OS-account operation, not a filesystem sandbox.
	if err := r.verifyRoot(); err != nil {
		return err
	}
	job := &shellJob{done: make(chan struct{}), cancel: make(chan struct{})}
	if req.Capture {
		job.output.capture(req.Sudo, req.Command)
	}
	cmd := exec.Command("/bin/bash", "-c", req.Command)
	var input *os.File
	if req.Sudo {
		var err error
		cmd, job.auth, input, err = newSudoCommand(r.server.sudoPath, filepath.Join(r.server.path, "botsteam-remote"), req.Command, &job.output)
		if err != nil {
			return err
		}
		defer input.Close()
	}
	cmd.Dir = r.workspace.ref.CanonicalRoot
	cmd.Env = runEnv(r.dir, nil) // SSH user's toolchain only; no local App environment
	cmd.Stdout = &job.output
	cmd.Stderr = &job.output
	if job.auth != nil {
		cmd.Stderr = job.auth
	}
	sup, err := process.Start(cmd)
	if err != nil {
		if job.auth != nil {
			job.auth.close()
		}
		return err
	}
	job.deadline = time.Now().Add(time.Duration(req.Timeout) * time.Second)
	job.sup = sup
	r.jobs[req.CallID] = job
	go func() {
		timer := time.NewTimer(time.Duration(req.Timeout) * time.Second)
		defer timer.Stop()
		select {
		case <-sup.Done():
		case <-r.ctx.Done():
		case <-job.cancel:
		case <-timer.C:
		}
		if job.auth != nil {
			job.auth.close()
			select {
			case <-sup.Done():
			case <-time.After(2500 * time.Millisecond):
			}
		}
		ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
		cleanup := sup.Stop(ctx)
		done()
		wait := sup.Wait()
		code := 0
		if wait != nil {
			code = 1
			var exit *exec.ExitError
			if errors.As(wait, &exit) {
				code = exit.ExitCode()
			}
		}
		if job.auth != nil {
			job.auth.mu.Lock()
			if job.auth.authenticated && !job.auth.cleaned {
				cleanup = ErrCleanupUnknown
			}
			job.auth.mu.Unlock()
		}
		state := "confirmed"
		if cleanup != nil {
			state = "unknown"
		}
		job.result = ShellResult{Done: true, ExitCode: code, Cleanup: state}
		var secrets []string
		if job.auth != nil {
			job.result.PasswordPrompt, job.result.Authenticated = job.auth.state()
			secrets = job.auth.finish()
		}
		var log runlog.Log
		if req.Capture {
			log = job.output.safeLog(secrets)
		}
		job.result.Output, job.result.OmittedBytes = job.output.finish(secrets)
		job.result.Truncated = job.result.OmittedBytes != 0
		if req.Capture {
			if job.auth != nil && log.Redacted {
				job.result.Output = log.Output
			}
			if log.Truncated {
				job.result.Summary = r.logs.Save(req.CallID, log)
				job.result.LogUnavailable = !job.result.Summary.Complete
			}
			job.output.safe, job.output.sudo = nil, nil
		}
		clear(secrets)
		close(job.done)
	}()
	return nil
}
func (r *helperToolRun) shellResult(id string) (ShellResult, error) {
	r.mu.Lock()
	job := r.jobs[id]
	r.mu.Unlock()
	if job == nil {
		return ShellResult{}, errors.New("unknown Shell call")
	}
	return job.snapshot(), nil
}
func (job *shellJob) snapshot() ShellResult {
	select {
	case <-job.done:
		return job.result
	default:
		out := ShellResult{}
		if job.auth != nil {
			out.PasswordPrompt, out.Authenticated = job.auth.state()
		}
		return out
	}
}

// cancelShell stops one non-sudo command and waits for its own process group
// cleanup. The tool session stays open for later calls; only a confirmed
// result is reported, so the caller falls back to stopping the whole session
// when cleanup is unknown. sudo commands keep the whole-session stop.
func (r *helperToolRun) cancelShell(ctx context.Context, id string) (ShellResult, error) {
	r.mu.Lock()
	job := r.jobs[id]
	closed := r.closed
	r.mu.Unlock()
	if job == nil {
		return ShellResult{}, errors.New("unknown Shell call")
	}
	if closed || job.auth != nil {
		return ShellResult{}, ErrCleanupUnknown
	}
	job.cancelOnce.Do(func() { close(job.cancel) })
	select {
	case <-job.done:
	case <-ctx.Done():
		return ShellResult{}, ErrCleanupUnknown
	}
	if job.result.Cleanup != "confirmed" {
		return job.result, ErrCleanupUnknown
	}
	return job.result, nil
}
func (r *helperToolRun) stop(ctx context.Context) (CleanupReceipt, error) {
	r.mu.Lock()
	if r.receipt != nil {
		out := *r.receipt
		r.mu.Unlock()
		if out.Cleanup != "confirmed" {
			return out, ErrCleanupUnknown
		}
		return out, nil
	}
	r.closed = true
	r.cancel()
	jobs := make([]*shellJob, 0, len(r.jobs))
	for _, j := range r.jobs {
		jobs = append(jobs, j)
	}
	queries := make([]*queryJob, 0, len(r.queries))
	for _, j := range r.queries {
		queries = append(queries, j)
	}
	r.mu.Unlock()
	var err error
	for _, job := range jobs {
		if job.auth == nil {
			err = errors.Join(err, job.sup.Stop(ctx))
		} else {
			job.auth.close()
		}
		select {
		case <-job.done:
			if job.result.Cleanup != "confirmed" {
				err = errors.Join(err, ErrCleanupUnknown)
			}
		case <-ctx.Done():
			err = errors.Join(err, ErrCleanupUnknown)
		}
	}
	for _, job := range queries {
		select {
		case <-job.done:
		case <-ctx.Done():
			err = errors.Join(err, ErrCleanupUnknown)
		}
	}
	if r.logs != nil {
		err = errors.Join(err, r.server.logs.RevokeRun(r.logOwner.RunID))
	}
	if err == nil {
		err = os.RemoveAll(r.dir)
	}
	state := "confirmed"
	if err != nil {
		state = "unknown"
	}
	out := CleanupReceipt{RunHandle: r.request.RunHandle, RunNonce: r.request.RunNonce, Epoch: r.server.epoch, SupervisorInstance: r.ack.Supervisor, HostBootIdentity: r.ack.Boot, ProcessCreationIdentity: r.ack.Creation, Cleanup: state, Drain: "complete", At: time.Now().UTC()}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receipt != nil {
		out = *r.receipt
	} else {
		if e := r.server.persistReceipt(out); e != nil {
			err = errors.Join(err, e)
			out.Cleanup = "unknown"
		}
		r.receipt = &out
	}
	if err != nil || out.Cleanup != "confirmed" {
		return out, errors.Join(ErrCleanupUnknown, err)
	}
	r.server.mu.Lock()
	delete(r.server.toolRuns, r.request.RunHandle)
	r.server.mu.Unlock()
	return out, nil
}

// ToolRun is a local binding to a remote tool-session, not a Pi transport.
type ToolRun struct {
	conn     *connection
	request  ToolRunRequest
	ack      startAck
	mu       sync.Mutex
	receipt  *CleanupReceipt
	started  bool
	beginErr error
	stopping bool
}

func (m *Manager) BindTools(id string, req ToolRunRequest) (*ToolRun, error) {
	c, err := m.ready(id)
	if err != nil {
		return nil, err
	}
	if req.Workspace.AuthorityID != id || req.RunHandle == "" || len(req.RunNonce) != 48 {
		return nil, ErrNotStarted
	}
	r := &ToolRun{conn: c, request: req}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.toolRuns == nil {
		c.toolRuns = map[string]*ToolRun{}
	}
	if c.toolRuns[req.RunHandle] != nil || len(c.toolRuns) >= 128 {
		return nil, ErrNotStarted
	}
	c.toolRuns[req.RunHandle] = r
	return r, nil
}
func (r *ToolRun) Begin(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receipt != nil || r.stopping {
		return ErrToolSessionClosed
	}
	if r.started {
		return r.beginErr
	}
	r.started = true // uncertain start is never replayed or treated as not-started
	if err := r.conn.peer.call(ctx, r.request.RunHandle, "tools_begin", r.request, &r.ack); err != nil {
		r.beginErr = errors.Join(ErrCleanupUnknown, err)
		return r.beginErr
	}
	if r.ack.Supervisor == "" || r.ack.Boot != "tool-session" || r.ack.Creation == "" {
		r.beginErr = ErrCleanupUnknown
		return r.beginErr
	}
	return nil
}

// Workspace uses the Run's original transport even after authority reconnects.
// The first tool starts this non-model session only after the engine has persisted
// its execution fence; neither the client factory nor BindTools sends a request.
func (r *ToolRun) Workspace(ctx context.Context) (WorkspaceIO, error) {
	r.conn.mu.Lock()
	ready := r.conn.status.Stage == "ready"
	r.conn.mu.Unlock()
	if !ready {
		return nil, ErrOffline
	}
	if err := r.Begin(ctx); err != nil {
		return nil, err
	}
	if r.conn.peer.capabilities.files && r.conn.peer.capabilities.lines {
		return &remoteWorkspace{c: r.conn, ref: r.request.Workspace, run: r}, nil
	}
	var actual WorkspaceRef
	if err := r.conn.peer.call(ctx, "", "resolve", struct {
		Path string `json:"path"`
	}{r.request.Workspace.CanonicalRoot}, &actual); err != nil {
		return nil, err
	}
	if actual.RootIdentity != r.request.Workspace.RootIdentity || actual.CanonicalRoot != r.request.Workspace.CanonicalRoot {
		return nil, ErrEscape
	}
	return &remoteWorkspace{c: r.conn, ref: r.request.Workspace, run: r}, nil
}

func (r *ToolRun) Shell(ctx context.Context, callID, command string, timeout int) (ShellResult, error) {
	return r.shell(ctx, callID, command, timeout, false, nil)
}
func (r *ToolRun) shell(ctx context.Context, callID, command string, timeout int, sudo bool, secret func(context.Context, bool) (string, error)) (ShellResult, error) {
	if sudo || r.conn.peer.capabilities.wait {
		bounded, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		stop := context.AfterFunc(r.conn.peer.ctx, cancel)
		defer cancel()
		defer stop()
		ctx = bounded
	}
	settled, callStopped := false, false
	defer func() {
		if !settled && !callStopped {
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_, _ = r.Stop(stop)
		}
	}()
	if err := r.Begin(ctx); err != nil {
		return ShellResult{}, err
	}
	// A cancelled call first tries to stop only its own command, so a later
	// call in this Run still has a tool session (codemode cancels running
	// calls when a sibling fails). Unknown cleanup, an uncertain start, sudo
	// or an older helper without shell_cancel stop the whole session as before.
	req := ShellRequest{Nonce: r.request.RunNonce, CallID: callID, Command: command, Timeout: timeout, Sudo: sudo, Capture: r.conn.peer.capabilities.logs}
	if err := r.conn.peer.call(ctx, r.request.RunHandle, "shell_start", req, nil); err != nil {
		return ShellResult{}, err
	}
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	sent := 0
	poll := ShellRequest{Nonce: r.request.RunNonce, CallID: callID}
	kind := "shell_poll"
	if r.conn.peer.capabilities.wait {
		kind = shellWait
		poll.WaitMS = 1000
	}
	for {
		var result ShellResult
		if err := r.conn.peer.call(ctx, r.request.RunHandle, kind, poll, &result); err != nil {
			if ctx.Err() != nil && !sudo {
				callStopped = r.cancelShell(callID)
			}
			return result, err
		}
		if !result.Done && sudo && !result.Authenticated && result.PasswordPrompt > sent {
			if result.PasswordPrompt > 2 || secret == nil {
				return ShellResult{}, errors.New("sudo authentication failed; no further automatic attempts")
			}
			value, err := secret(ctx, sent > 0)
			if err != nil {
				return ShellResult{}, err
			}
			input := shellSecretRequest{Nonce: r.request.RunNonce, CallID: callID, Attempt: result.PasswordPrompt, Secret: []byte(value)}
			value = ""
			err = r.conn.peer.call(ctx, r.request.RunHandle, "shell_secret", input, nil)
			clear(input.Secret)
			if err != nil {
				return ShellResult{}, err
			}
			sent = result.PasswordPrompt
		}
		if result.Done {
			if result.Cleanup != "confirmed" {
				return result, ErrCleanupUnknown
			}
			settled = true
			if !req.Capture {
				result.LogUnavailable = true
			}
			return result, nil
		}
		if kind == shellWait && !result.Busy {
			poll.Prompt, poll.Authenticated = result.PasswordPrompt, result.Authenticated
			continue
		}
		select {
		case <-ctx.Done():
			if !sudo && r.cancelShell(callID) {
				callStopped = true
				return ShellResult{}, ctx.Err()
			}
			return ShellResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// cancelShell asks the helper to stop one started command. It reports true
// only for a done result with confirmed process-group cleanup; any error
// (including "helper request kind forbidden" from an older helper) leaves the
// whole-session stop to the caller.
func (r *ToolRun) cancelShell(callID string) bool {
	ctx, done := context.WithTimeout(context.Background(), 8*time.Second)
	defer done()
	var result ShellResult
	if err := r.conn.peer.call(ctx, r.request.RunHandle, "shell_cancel", ShellRequest{Nonce: r.request.RunNonce, CallID: callID}, &result); err != nil {
		return false
	}
	return result.Done && result.Cleanup == "confirmed"
}
func (r *ToolRun) confirmed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.receipt != nil && r.receipt.Cleanup == "confirmed"
}
func (r *ToolRun) Stop(ctx context.Context) (CleanupReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopping = true
	if r.receipt != nil {
		return *r.receipt, nil
	}
	out := CleanupReceipt{RunHandle: r.request.RunHandle, RunNonce: r.request.RunNonce, Epoch: r.conn.status.Epoch, Cleanup: "confirmed", Drain: "complete", At: time.Now().UTC()}
	if r.started {
		// A started session must supply its own proof; never return a synthetic
		// confirmation if a stop times out while a query is still reaping.
		out = CleanupReceipt{}
		if err := r.conn.peer.call(ctx, r.request.RunHandle, "tools_stop", struct{ Nonce string }{r.request.RunNonce}, &out); err != nil {
			out.Cleanup = "unknown"
			return out, errors.Join(ErrCleanupUnknown, err)
		}
		if out.Cleanup != "confirmed" || out.RunHandle != r.request.RunHandle || out.RunNonce != r.request.RunNonce || out.Epoch != r.conn.status.Epoch || out.SupervisorInstance == "" || out.HostBootIdentity != "tool-session" || out.ProcessCreationIdentity == "" || out.At.IsZero() || out.At.After(time.Now().Add(time.Minute)) {
			out.Cleanup = "unknown"
			return out, ErrCleanupUnknown
		}
		// A lost begin ACK cannot have admitted a command. The authenticated,
		// nonce/epoch-bound stop receipt supplies the missing session identity.
		if r.ack.Supervisor == "" && r.beginErr != nil {
			r.ack = startAck{Supervisor: out.SupervisorInstance, Boot: out.HostBootIdentity, Creation: out.ProcessCreationIdentity}
		}
		if out.Cleanup != "confirmed" || out.RunHandle != r.request.RunHandle || out.RunNonce != r.request.RunNonce || out.Epoch != r.conn.status.Epoch || out.SupervisorInstance != r.ack.Supervisor || out.HostBootIdentity != r.ack.Boot || out.ProcessCreationIdentity != r.ack.Creation || out.At.IsZero() {
			out.Cleanup = "unknown"
			return out, ErrCleanupUnknown
		}
	}
	r.receipt = &out
	return out, nil
}
func (r *ToolRun) Forget() {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	if r.confirmed() {
		delete(r.conn.toolRuns, r.request.RunHandle)
	}
}

// Offline reports that this Run's frozen connection can no longer carry tool
// requests. Recovery never revives it: a replacement connection needs a NEW
// tool session (see CleanupFence/AdoptReceipt).
func (r *ToolRun) Offline() bool {
	r.conn.mu.Lock()
	stage, p := r.conn.status.Stage, r.conn.peer
	r.conn.mu.Unlock()
	if stage != "ready" || p == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// CleanupFence names the remote tool session whose durable receipt must be
// confirmed before a replacement session may start. needed is false when no
// session was ever begun or a receipt is already held.
func (r *ToolRun) CleanupFence() (handle, nonce string, epoch uint64, needed bool) {
	r.conn.mu.Lock()
	epoch = r.conn.status.Epoch
	r.conn.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.request.RunHandle, r.request.RunNonce, epoch, r.started && r.receipt == nil
}

// AdoptReceipt records the helper's durable receipt for THIS session, read over
// a replacement connection (Manager.ReadReceipt). It never fabricates cleanup:
// the receipt must match the session's handle, nonce, epoch and begin ACK.
func (r *ToolRun) AdoptReceipt(rc CleanupReceipt) error {
	r.conn.mu.Lock()
	epoch := r.conn.status.Epoch
	r.conn.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receipt != nil {
		if r.receipt.Cleanup == "confirmed" {
			return nil
		}
		return ErrCleanupUnknown
	}
	if rc.Cleanup != "confirmed" || rc.RunHandle != r.request.RunHandle || rc.RunNonce != r.request.RunNonce || rc.Epoch != epoch || rc.SupervisorInstance == "" || rc.HostBootIdentity != "tool-session" || rc.ProcessCreationIdentity == "" || rc.At.IsZero() {
		return ErrCleanupUnknown
	}
	if r.ack.Supervisor != "" && (rc.SupervisorInstance != r.ack.Supervisor || rc.ProcessCreationIdentity != r.ack.Creation) {
		return ErrCleanupUnknown
	}
	r.receipt = &rc
	return nil
}

// Strict decoding prevents accidental addition of credentials to the tool wire.
func decodeToolRequest(raw json.RawMessage, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(out)
}

// Reject a whole account home as private runtime storage; never chmod/move it.
func validateRuntimeHome(base, home string) error {
	if home != "" && filepath.Clean(base) == filepath.Clean(home) {
		return errors.New("private_install_base_is_account_home: use a dedicated .botsteam-remote directory, not the whole account home; existing files are unchanged")
	}
	return nil
}

// CredentialTarget never resolves an authority to a newer connection.
func (r *ToolRun) CredentialTarget() (Profile, ConnectionStatus) {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	return r.conn.profile, r.conn.status
}

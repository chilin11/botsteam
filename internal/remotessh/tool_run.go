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
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
)

// ToolRunRequest deliberately has no environment, Provider, prompt or model.
// The agent and its credentials stay in the local application.
type ToolRunRequest struct {
	RunHandle string       `json:"run_handle"`
	RunNonce  string       `json:"run_nonce"`
	Workspace WorkspaceRef `json:"workspace"`
}
type ShellRequest struct {
	Nonce   string `json:"nonce"`
	CallID  string `json:"call_id"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}
type ShellResult struct {
	Done      bool   `json:"done"`
	Output    string `json:"output"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated"`
	Cleanup   string `json:"cleanup"`
}

type shellOutput struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
}

func (b *shellOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	left := 128*1024 - len(b.data)
	if n > left {
		b.truncated = true
		p = p[:left]
	}
	b.data = append(b.data, p...)
	return n, nil
}

type shellJob struct {
	sup    *process.Supervisor
	output shellOutput
	done   chan struct{}
	result ShellResult
}
type helperToolRun struct {
	mu        sync.Mutex
	server    *helperServer
	request   ToolRunRequest
	ack       startAck
	workspace *FileWorkspace
	dir       string
	ctx       context.Context
	cancel    context.CancelFunc
	jobs      map[string]*shellJob
	closed    bool
	receipt   *CleanupReceipt
}

func (s *helperServer) beginTools(req ToolRunRequest) (*helperToolRun, error) {
	if !sessionName.MatchString(req.RunHandle) || len(req.RunNonce) != 48 {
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
	if s.toolRuns[req.RunHandle] != nil || s.runs[req.RunHandle] != nil || len(s.toolRuns) >= 128 {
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
	check, err := OpenFileWorkspace(r.workspace.ref.CanonicalRoot, r.server.private)
	if err != nil {
		return err
	}
	identity := check.ref.RootIdentity
	check.Close()
	if identity != r.workspace.ref.RootIdentity {
		return ErrEscape
	}
	cmd := exec.Command("/bin/bash", "-c", req.Command)
	cmd.Dir = r.workspace.ref.CanonicalRoot
	cmd.Env = runEnv(r.dir, nil) // SSH user's toolchain only; no local App environment
	job := &shellJob{done: make(chan struct{})}
	cmd.Stdout = &job.output
	cmd.Stderr = &job.output
	sup, err := process.Start(cmd)
	if err != nil {
		return err
	}
	job.sup = sup
	r.jobs[req.CallID] = job
	go func() {
		timer := time.NewTimer(time.Duration(req.Timeout) * time.Second)
		defer timer.Stop()
		select {
		case <-sup.Done():
		case <-r.ctx.Done():
		case <-timer.C:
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
		job.output.mu.Lock()
		out := string(bytes.ToValidUTF8(job.output.data, []byte("�")))
		truncated := job.output.truncated
		job.output.mu.Unlock()
		state := "confirmed"
		if cleanup != nil {
			state = "unknown"
		}
		job.result = ShellResult{Done: true, Output: out, ExitCode: code, Truncated: truncated, Cleanup: state}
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
	select {
	case <-job.done:
		return job.result, nil
	default:
		return ShellResult{}, nil
	}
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
	r.mu.Unlock()
	var err error
	for _, job := range jobs {
		err = errors.Join(err, job.sup.Stop(ctx))
		select {
		case <-job.done:
			if job.result.Cleanup != "confirmed" {
				err = errors.Join(err, ErrCleanupUnknown)
			}
		case <-ctx.Done():
			err = errors.Join(err, ErrCleanupUnknown)
		}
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
	if c.toolRuns[req.RunHandle] != nil || c.runs[req.RunHandle] != nil || len(c.toolRuns) >= 128 {
		return nil, ErrNotStarted
	}
	c.toolRuns[req.RunHandle] = r
	return r, nil
}
func (r *ToolRun) Begin(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receipt != nil {
		return ErrOffline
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
	if err := r.Begin(ctx); err != nil {
		return ShellResult{}, err
	}
	defer func() {
		if ctx.Err() != nil {
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_, _ = r.Stop(stop)
		}
	}()
	req := ShellRequest{Nonce: r.request.RunNonce, CallID: callID, Command: command, Timeout: timeout}
	if err := r.conn.peer.call(ctx, r.request.RunHandle, "shell_start", req, nil); err != nil {
		return ShellResult{}, err
	}
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	for {
		var result ShellResult
		if err := r.conn.peer.call(ctx, r.request.RunHandle, "shell_poll", ShellRequest{Nonce: r.request.RunNonce, CallID: callID}, &result); err != nil {
			return result, err
		}
		if result.Done {
			if result.Cleanup != "confirmed" {
				return result, ErrCleanupUnknown
			}
			return result, nil
		}
		select {
		case <-ctx.Done():
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_, err := r.Stop(stop)
			return ShellResult{}, errors.Join(ctx.Err(), err)
		case <-timer.C:
		}
	}
}
func (r *ToolRun) confirmed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.receipt != nil && r.receipt.Cleanup == "confirmed"
}
func (r *ToolRun) Stop(ctx context.Context) (CleanupReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.receipt != nil {
		return *r.receipt, nil
	}
	out := CleanupReceipt{RunHandle: r.request.RunHandle, RunNonce: r.request.RunNonce, Epoch: r.conn.status.Epoch, Cleanup: "confirmed", Drain: "complete", At: time.Now().UTC()}
	if r.started {
		if err := r.conn.peer.call(ctx, r.request.RunHandle, "tools_stop", struct{ Nonce string }{r.request.RunNonce}, &out); err != nil {
			return out, errors.Join(ErrCleanupUnknown, err)
		}
		if out.Cleanup != "confirmed" || out.RunHandle != r.request.RunHandle || out.RunNonce != r.request.RunNonce || out.Epoch != r.conn.status.Epoch || out.SupervisorInstance == "" || out.HostBootIdentity != "tool-session" || out.ProcessCreationIdentity == "" || out.At.IsZero() || out.At.After(time.Now().Add(time.Minute)) {
			return out, ErrCleanupUnknown
		}
		// A lost begin ACK cannot have admitted a command. The authenticated,
		// nonce/epoch-bound stop receipt supplies the missing session identity.
		if r.ack.Supervisor == "" && r.beginErr != nil {
			r.ack = startAck{Supervisor: out.SupervisorInstance, Boot: out.HostBootIdentity, Creation: out.ProcessCreationIdentity}
		}
		if out.Cleanup != "confirmed" || out.RunHandle != r.request.RunHandle || out.RunNonce != r.request.RunNonce || out.Epoch != r.conn.status.Epoch || out.SupervisorInstance != r.ack.Supervisor || out.HostBootIdentity != r.ack.Boot || out.ProcessCreationIdentity != r.ack.Creation || out.At.IsZero() {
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

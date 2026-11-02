package remotessh

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
)

type helperRun struct {
	mu         sync.Mutex
	writeMu    sync.Mutex
	server     *helperServer
	request    StartRequest
	workspace  *FileWorkspace
	ack        startAck
	supervisor *process.Supervisor
	input      io.WriteCloser
	output     io.ReadCloser
	dir        string
	cap        string
	http       *http.Server
	listener   net.Listener
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	readDone   chan struct{}
	ready      chan struct{}
	readyOnce  sync.Once
	receipt    CleanupReceipt
	drainErr   error
	grants     map[string]FileGrant
	usedGrants map[string]bool
	httpSem    chan struct{}
}

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
var sessionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Only these nonsecret, Run-scoped identifiers reach the pinned extension.
var hookEnv = map[string]string{"cache_key": "BOTSTEAM_CACHE_KEY", "session_affinity": "BOTSTEAM_SESSION_AFFINITY", "service_tier": "BOTSTEAM_SERVICE_TIER", "service_tier_provider": "BOTSTEAM_SERVICE_TIER_PROVIDER", "service_tier_model": "BOTSTEAM_SERVICE_TIER_MODEL", "toolset": "BOTSTEAM_TOOLSET"}

func isolatedEnv(dir string, extra map[string]string) []string {
	env := map[string]string{"PATH": "/usr/bin:/bin", "HOME": dir, "USERPROFILE": dir, "TMPDIR": dir, "TMP": dir, "TEMP": dir, "PI_CODING_AGENT_DIR": dir, "NO_COLOR": "1", "TERM": "dumb", "LANG": "C.UTF-8"}
	if runtime.GOOS == "windows" {
		env["SystemRoot"] = os.Getenv("SystemRoot")
		env["WINDIR"] = os.Getenv("WINDIR")
		env["PATH"] = filepath.Join(env["SystemRoot"], "System32")
	}
	for k, v := range extra {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}
func validateRun(req StartRequest) error {
	if req.RunHandle == "" || len(req.RunHandle) > 128 || len(req.RunNonce) < 32 || len(req.SystemPrompt) > 256*1024 || req.ProviderID == "" || req.ModelID == "" {
		return errors.New("incomplete bounded Run configuration")
	}
	if len(req.Extension) == 0 || len(req.Extension) > 256*1024 || digest(req.Extension) != req.ExtensionSHA256 || req.ExtensionSHA256 != RemoteControlExtensionSHA256() {
		return errors.New("remote control extension differs from compiled pin")
	}
	if len(req.AgentSettings) > 128*1024 || len(req.AgentSettings) > 0 && !json.Valid(req.AgentSettings) {
		return errors.New("invalid nonsecret models configuration")
	}
	for k, v := range req.Env {
		upper := strings.ToUpper(k)
		if !envName.MatchString(k) || len(v) > 64*1024 || strings.ContainsRune(v, 0) || strings.HasPrefix(upper, "BOTSTEAM_") || strings.HasPrefix(upper, "PI_") || strings.HasPrefix(upper, "SSH_") || strings.HasPrefix(upper, "LD_") || strings.HasPrefix(upper, "DYLD_") || strings.HasPrefix(upper, "BUN_") || strings.HasPrefix(upper, "NODE_") {
			return errors.New("unsafe remote environment override")
		}
		switch upper {
		case "PATH", "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP", "SHELL", "COMSPEC", "SYSTEMROOT", "WINDIR", "ENV", "BASH_ENV":
			return errors.New("remote runtime environment override forbidden")
		}
	}
	for k, v := range req.Hooks {
		if hookEnv[k] == "" || len(v) > 512 || strings.ContainsAny(v, "\x00\r\n") {
			return errors.New("remote Run hook not allowlisted")
		}
	}
	if req.SessionKey != "" || req.SessionID != "" {
		if !sessionName.MatchString(req.SessionKey) || !sessionName.MatchString(req.SessionID) {
			return errors.New("invalid remote session identity")
		}
	} else if req.SessionMustExist {
		return errors.New("remote session identity required")
	}
	for _, t := range req.AllowedTools {
		if !remoteToolAllowed(t, runtime.GOOS) {
			return fmt.Errorf("remote tool not implemented/allowed: %s", t)
		}
	}
	return nil
}
func remoteToolAllowed(t, goos string) bool {
	switch t {
	case "read", "write", "edit", "ls", "todo_write", "ask_user", "memory_search", "memory_save", "memory_forget", "task_history", "skill_save", "skill_list", "skill_read", "team_list", "delegate_tasks", "delegate_task", "task_result", "Browser", "preview_file":
		return true
	case "bash":
		return goos != "windows"
	case "powershell":
		return goos == "windows"
	default:
		return false
	}
}
func (s *helperServer) start(ctx context.Context, req StartRequest) (run *helperRun, err error) {
	// Failures before process creation, or after a CONFIRMED cleanup, are
	// definitive; only those are reported as not started (never quarantined).
	started, placed := false, false
	defer func() {
		if err == nil || started {
			return
		}
		if placed {
			s.mu.Lock()
			if s.runs[req.RunHandle] == nil {
				delete(s.runs, req.RunHandle)
			}
			s.mu.Unlock()
		}
		err = fmt.Errorf("%w: %v", ErrNotStarted, err)
	}()
	if e := validateRun(req); e != nil {
		return nil, e
	}
	w, e := s.workspace(req.Workspace)
	if e != nil {
		return nil, e
	}
	// Rules must be readable BEFORE a process/provider secret is started.
	if _, e = w.Rules(ctx); e != nil {
		return nil, e
	}
	s.mu.Lock()
	if _, exists := s.runs[req.RunHandle]; exists || len(s.runs) >= 128 {
		s.mu.Unlock()
		return nil, errors.New("Run handle reused or helper Run limit exceeded")
	}
	s.runs[req.RunHandle] = nil
	placed = true
	s.mu.Unlock()
	dir, e := os.MkdirTemp(s.path, "run-*")
	if e != nil {
		return nil, e
	}
	if e = checkPrivate(dir, true); e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	if len(req.AgentSettings) > 0 {
		if e = os.WriteFile(filepath.Join(dir, "models.json"), req.AgentSettings, 0600); e != nil {
			os.RemoveAll(dir)
			return nil, e
		}
	}
	extension := filepath.Join(dir, "control.ts")
	if e = os.WriteFile(extension, req.Extension, 0600); e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	life, cancel := context.WithCancel(s.peer.ctx)
	r := &helperRun{server: s, request: req, workspace: w, dir: dir, cap: randomID(), listener: listener, ctx: life, cancel: cancel, done: make(chan struct{}), readDone: make(chan struct{}), ready: make(chan struct{}), grants: map[string]FileGrant{}, usedGrants: map[string]bool{}, httpSem: make(chan struct{}, 8)}
	r.http = &http.Server{Handler: http.HandlerFunc(r.serveHTTP), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go r.http.Serve(listener)
	args := piArgs(req.SystemPrompt, extension)
	if req.SessionKey != "" {
		sessions := filepath.Join(s.private, "sessions")
		if e = os.Mkdir(sessions, 0700); e != nil && !os.IsExist(e) {
			r.closeUnstarted()
			return nil, e
		}
		history := filepath.Join(sessions, req.SessionKey)
		if e = os.Mkdir(history, 0700); e != nil && !os.IsExist(e) {
			r.closeUnstarted()
			return nil, e
		}
		if e = errors.Join(checkPrivate(sessions, true), checkPrivate(history, true)); e != nil {
			r.closeUnstarted()
			return nil, e
		}
		if req.SessionMustExist {
			entries, readErr := os.ReadDir(history)
			if readErr != nil || len(entries) == 0 {
				r.closeUnstarted()
				return nil, errors.New("remote session history unavailable; the Run was not resumed on an empty history")
			}
		}
		for i := range args {
			if args[i] == "--no-session" {
				args = append(append(append([]string{}, args[:i]...), "--session-dir", history, "--session-id", req.SessionID), args[i+1:]...)
				break
			}
		}
	}
	args = append(args, "--provider", req.ProviderID, "--model", req.ModelID)
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	// --tools filters built-in AND extension tools. The pinned extension
	// re-registers read/write/edit/ls under the same names (replacing the
	// built-ins with the shared CAS executor); only the native Shell is built-in.
	args = append(args, "--tools", strings.Join(req.AllowedTools, ","))
	cmd := exec.Command(s.pi, args...)
	cmd.Dir = w.ref.CanonicalRoot
	env := map[string]string{}
	for k, v := range req.Env {
		env[k] = v
	}
	env["BOTSTEAM_BRIDGE_URL"] = "http://" + listener.Addr().String()
	env["BOTSTEAM_REMOTE_CAP"] = r.cap
	env["BOTSTEAM_REMOTE_TOOLS"] = string(mustJSON(req.AllowedTools))
	env["BOTSTEAM_REMOTE_READY"] = randomID()
	env["BOTSTEAM_SYSTEM_PROMPT"] = req.SystemPrompt
	env["BOTSTEAM_REMOTE_PROVIDER"] = req.ProviderID
	for k, v := range req.Hooks {
		env[hookEnv[k]] = v
	}
	// The Run behaves like the SSH user's login shell (see loginenv.go).
	cmd.Env = runEnv(dir, env)
	cmd.Stderr = io.Discard
	input, e := cmd.StdinPipe()
	if e != nil {
		r.closeUnstarted()
		return nil, e
	}
	output, e := cmd.StdoutPipe()
	if e != nil {
		input.Close()
		r.closeUnstarted()
		return nil, e
	}
	r.input = input
	r.output = output
	sup, e := process.Start(cmd)
	if e != nil {
		input.Close()
		output.Close()
		r.closeUnstarted()
		return nil, e
	}
	started = true
	r.supervisor = sup
	boot, creation := sup.Identity()
	r.ack = startAck{Supervisor: s.instance + ":" + randomID(), Boot: boot, Creation: creation}
	r.request.Env = nil
	r.request.AgentSettings = nil
	r.request.Extension = nil
	s.mu.Lock()
	s.runs[req.RunHandle] = r
	s.mu.Unlock()
	readyMarker := env["BOTSTEAM_REMOTE_READY"]
	clear(env)
	clear(req.Env)
	go r.readLoop(readyMarker)
	go r.monitor()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	abandon := func(reason error) (*helperRun, error) {
		stop, done := context.WithTimeout(context.Background(), 3*time.Second)
		_, stopErr := r.stop(stop)
		done()
		if stopErr != nil {
			return nil, errors.Join(ErrCleanupUnknown, reason)
		}
		started = false // supervisor receipt confirmed cleanup: definitive failure
		return nil, reason
	}
	select {
	case <-ctx.Done():
		return abandon(ctx.Err())
	case <-timer.C:
		return abandon(fmt.Errorf("%w: pinned_extension_startup_probe_not_confirmed", ErrUnsupported))
	case <-r.done:
		return abandon(errors.New("Pi exited before extension startup probe"))
	case <-r.ready:
		if boot == "" || creation == "" {
			return nil, ErrCleanupUnknown
		}
		return r, nil
	}
}
func mustJSON(v any) []byte          { b, _ := json.Marshal(v); return b }
func (r *helperRun) closeUnstarted() { r.cancel(); r.http.Close(); os.RemoveAll(r.dir) }
func (r *helperRun) readLoop(marker string) {
	defer close(r.readDone)
	scanner := bufio.NewScanner(r.output)
	scanner.Buffer(make([]byte, 64*1024), maxFrameBytes/2)
	for scanner.Scan() {
		raw := append(json.RawMessage(nil), scanner.Bytes()...)
		if !json.Valid(raw) {
			r.mu.Lock()
			r.drainErr = errors.New("invalid Pi JSONL")
			r.mu.Unlock()
			return
		}
		var notice struct {
			Type    string `json:"type"`
			Method  string `json:"method"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &notice)
		if notice.Type == "extension_ui_request" && notice.Method == "notify" && notice.Message == marker {
			r.readyOnce.Do(func() { close(r.ready) })
		}
		ctx, cancel := context.WithTimeout(r.server.peer.ctx, 5*time.Second)
		e := r.server.peer.send(ctx, frame{Run: r.request.RunHandle, Kind: "rpc_event", Body: raw})
		cancel()
		if e != nil {
			r.mu.Lock()
			r.drainErr = e
			r.mu.Unlock()
			return
		}
	}
	if e := scanner.Err(); e != nil {
		r.mu.Lock()
		r.drainErr = e
		r.mu.Unlock()
	}
}
func (r *helperRun) writeRPC(ctx context.Context, raw json.RawMessage) error {
	if len(raw) > maxFrameBytes/2 || !json.Valid(raw) {
		return errors.New("invalid bounded Pi input")
	}
	// Keep only Pi RPC, never a second helper command/shell protocol. The local
	// piruntime client decides what commands to send; no automatic prompt replay.
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	select {
	case <-r.done:
		return errors.New("Run exited")
	default:
	}
	stop := context.AfterFunc(ctx, func() { r.input.Close() })
	defer stop()
	_, e := r.input.Write(append(append([]byte(nil), raw...), '\n'))
	return e
}
func (r *helperRun) monitor() {
	// Transport failure/heartbeat cancellation always fences the Job/group; a
	// receipt can remain unknown when event drain or cleanup could not finish.
	select {
	case <-r.ctx.Done():
	case <-r.supervisor.Done():
	case <-r.readDone:
	}
	r.cancel()
	r.http.Close()
	r.mu.Lock()
	r.cap = ""
	clear(r.grants)
	r.mu.Unlock()
	// Abort is best-effort and has its own bounded write; termination never waits
	// indefinitely behind an authorization callback or blocked stdout consumer.
	abortCtx, abortCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_ = r.writeRPC(abortCtx, json.RawMessage(`{"type":"abort"}`))
	abortCancel()
	r.input.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	cleanup := r.supervisor.Stop(ctx)
	cancel()
	if cleanup != nil {
		r.output.Close()
	}
	drain := time.NewTimer(time.Second)
	select {
	case <-r.readDone:
	case <-drain.C:
		r.output.Close()
		r.mu.Lock()
		r.drainErr = ErrCleanupUnknown
		r.mu.Unlock()
	}
	drain.Stop()
	receipt := CleanupReceipt{RunHandle: r.request.RunHandle, Epoch: r.server.epoch, RunNonce: r.request.RunNonce, SupervisorInstance: r.ack.Supervisor, HostBootIdentity: r.ack.Boot, ProcessCreationIdentity: r.ack.Creation, Cleanup: "unknown", At: time.Now().UTC()}
	r.mu.Lock()
	drainErr := r.drainErr
	r.mu.Unlock()
	if cleanup == nil {
		if e := r.supervisor.Wait(); e != nil {
			receipt.Exit = "nonzero"
		} else {
			receipt.Exit = "zero"
		}
	}
	removeErr := os.RemoveAll(r.dir)
	receipt.Drain = "complete"
	if drainErr != nil {
		receipt.Drain = "incomplete"
	}
	// Confirmation is about the remote process group and private Run files only.
	if cleanup == nil && removeErr == nil && receipt.HostBootIdentity != "" && receipt.ProcessCreationIdentity != "" {
		receipt.Cleanup = "confirmed"
	}
	if e := r.server.persistReceipt(receipt); e != nil {
		receipt.Cleanup = "unknown"
	}
	r.mu.Lock()
	r.receipt = receipt
	r.mu.Unlock()
	raw, _ := marshal(receipt)
	send, cancelSend := context.WithTimeout(context.Background(), time.Second)
	_ = r.server.peer.send(send, frame{Run: r.request.RunHandle, Kind: "cleanup_receipt", Body: raw})
	cancelSend()
	close(r.done)
}
func (r *helperRun) stop(ctx context.Context) (CleanupReceipt, error) {
	r.cancel()
	select {
	case <-ctx.Done():
		return CleanupReceipt{}, errors.Join(ErrCleanupUnknown, ctx.Err())
	case <-r.done:
		r.mu.Lock()
		receipt := r.receipt
		r.mu.Unlock()
		if receipt.Cleanup != "confirmed" {
			return receipt, ErrCleanupUnknown
		}
		return receipt, nil
	}
}

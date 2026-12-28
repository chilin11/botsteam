package piruntime

import (
	"botsteam/internal/core"
	"botsteam/internal/process"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const defaultTimeout, compactTimeout, maxRecordBytes = 30 * time.Second, 5 * time.Minute, 8 * 1024 * 1024

// safeBuffer acknowledges the complete write while retaining at most max bytes.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newSafeBuffer(n int) *safeBuffer { return &safeBuffer{max: n} }
func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}
func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Client owns one process group and one RPC stream. It cannot be restarted.
type Client struct {
	sideChat          *sideChatProof
	observer          *RunObserver
	firstPromptID     atomic.Pointer[string]
	firstTextObserved bool // owned by the reader

	cfg            Config
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout         io.ReadCloser
	stderr         *safeBuffer
	supervisor     *process.Supervisor
	transport      ProcessTransport
	cleanupErr     error
	finalWireErr   error // unexpected read/exit, not an owner-requested teardown
	stdoutClosing  atomic.Bool
	tempDir        string
	templateDir    string // Original host configuration root; never passed to Pi.
	closeWorkBuddy func()
	seq            uint64
	mu             sync.Mutex
	started        bool
	pending        map[string]chan *EventRecord
	runErr         error
	closed         atomic.Bool
	stopOnce       sync.Once
	stopCh         chan struct{}
	doneCh         chan struct{}
	readDone       chan struct{}
	writeSem       chan struct{}
	uiSem          chan struct{}
	runCtx         context.Context
	cancel         context.CancelFunc

	subMu        sync.RWMutex
	subscribers  map[chan EventRecord]bool // true: reliable (never dropped)
	promptMu     sync.Mutex
	resultMu     sync.Mutex
	changed      chan struct{}
	prompted     bool
	accepted     bool
	settled      bool
	terminal     bool
	finalText    string
	finalErr     error
	capturedStop string // exact current message_end text; not a terminal receipt
	projectedEnd bool   // validated oversized agent_end in this prompt's current low-level run
	retrying     bool
}

func NewClient(cfg Config) (*Client, error) {
	if (cfg.ACPCoordinatorSocket != "" || cfg.ACPDeliverySocket != "" || cfg.ACPBrowserSocket != "" || cfg.ACPHostShellSocket != "" || cfg.ACPResumeOnly) && (cfg.TransportFactory == nil || !core.IsACPProvider(cfg.ProviderID)) {
		return nil, errors.New("team MCP binding and resume-only sessions require the ACP transport")
	}
	if cfg.TransportFactory == nil && cfg.PiPath == "" {
		cfg.PiPath = ResolvePiPath()
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = "."
	}
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = defaultTimeout
	}
	if cfg.ApprovalTimeout <= 0 {
		cfg.ApprovalTimeout = defaultTimeout
	}
	var tempDir string
	templateDir := cfg.AgentDir
	if cfg.TransportFactory == nil {
		var err error
		tempDir, err = snapshotAgentConfig(cfg.AgentDir)
		if err != nil {
			return nil, err
		}
		cfg.AgentDir = tempDir
	}
	if cfg.TransportFactory == nil && cfg.TransientRetry {
		if err := snapshotTransientRetry(tempDir); err != nil {
			_ = os.RemoveAll(tempDir)
			return nil, err
		}
	}
	if cfg.TransportFactory == nil && cfg.AutoCompaction != nil {
		enabled := *cfg.AutoCompaction
		cfg.AutoCompaction = &enabled
		if err := snapshotCompaction(tempDir, enabled); err != nil {
			_ = os.RemoveAll(tempDir)
			return nil, err
		}
	}
	if strings.TrimSpace(cfg.SystemPrompt) == "" {
		cfg.SystemPrompt = defaultSystemPrompt
	}
	// Freeze the sole explicitly selected extension too; no live source reload.
	if cfg.TransportFactory == nil && cfg.ExtensionPath != "" {
		path, snapshotErr := snapshotExtension(cfg.ExtensionPath, tempDir)
		if snapshotErr != nil {
			_ = os.RemoveAll(tempDir)
			return nil, snapshotErr
		}
		cfg.ExtensionPath = path
	}
	if cfg.TransportFactory == nil && len(cfg.MCPSnapshot) > 0 {
		if len(cfg.MCPSnapshot) > 128*1024 || !json.Valid(cfg.MCPSnapshot) || cfg.ExtensionPath == "" {
			_ = os.RemoveAll(tempDir)
			return nil, errors.New("invalid explicit MCP snapshot")
		}
		if err := os.WriteFile(filepath.Join(tempDir, "botsteam-mcp.json"), cfg.MCPSnapshot, 0600); err != nil {
			_ = os.RemoveAll(tempDir)
			return nil, errors.New("write private MCP snapshot failed")
		}
		cfg.MCPSnapshot = append(json.RawMessage(nil), cfg.MCPSnapshot...)
	}
	// Copy caller-owned containers so runtime isolation cannot be changed later.
	env := make(map[string]string, len(cfg.Env))
	for k, v := range cfg.Env {
		env[k] = v
	}
	cfg.Env = env
	return &Client{cfg: cfg, templateDir: templateDir, tempDir: tempDir, stderr: newSafeBuffer(128 * 1024),
		pending: make(map[string]chan *EventRecord), subscribers: make(map[chan EventRecord]bool),
		stopCh: make(chan struct{}), doneCh: make(chan struct{}), readDone: make(chan struct{}),
		writeSem: make(chan struct{}, 1), uiSem: make(chan struct{}, 1), changed: make(chan struct{})}, nil
}

func validSessionID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func (c *Client) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() || c.started {
		return errors.New("Pi client is closed or already started")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.cfg.TransportFactory != nil {
		transport, err := c.cfg.TransportFactory(ctx, c.cfg, c.stderr)
		if err != nil {
			return err
		}
		c.transport = transport
		c.stdin, c.stdout = transport.Stdin(), transport.Stdout()
		c.started = true
		c.runCtx, c.cancel = context.WithCancel(ctx)
		go c.readLoop()
		go c.supervise()
		return nil
	}
	if err := checkProjectMigration(c.cfg.WorkDir); err != nil {
		return err
	}
	session := []string{"--no-session"}
	if c.cfg.SessionDir != "" && c.cfg.SessionID != "" {
		if !validSessionID(c.cfg.SessionID) {
			return errors.New("invalid Pi session id")
		}
		if err := EnsureSessionDirectory(c.cfg.SessionDir); err != nil {
			return fmt.Errorf("session dir: %w", err)
		}
		session = []string{"--session-dir", c.cfg.SessionDir, "--session-id", c.cfg.SessionID}
		if c.cfg.SessionFile != "" {
			if filepath.Clean(filepath.Dir(c.cfg.SessionFile)) != filepath.Clean(c.cfg.SessionDir) || filepath.Ext(c.cfg.SessionFile) != ".jsonl" {
				return errors.New("session file must belong to the private session directory")
			}
			st, err := os.Lstat(c.cfg.SessionFile)
			if err != nil || !st.Mode().IsRegular() {
				return errors.New("private session file is unavailable")
			}
			session = []string{"--session-dir", c.cfg.SessionDir, "--session", c.cfg.SessionFile}
		}
	}
	if WorkBuddyRegion(c.cfg.ProviderID) != "" {
		closeRelay, err := c.startWorkBuddy(ctx)
		if err != nil {
			return err
		}
		c.closeWorkBuddy = closeRelay
		defer func() {
			if !c.started && closeRelay != nil {
				closeRelay()
				c.closed.Store(true)
			}
		}()
	}
	args := []string{"--mode", "rpc"}
	args = append(args, session...)
	args = append(args, "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--system-prompt", c.cfg.SystemPrompt, "--append-system-prompt", "")
	if c.sideChat != nil {
		if c.sideChat.read {
			args = append(args, "--tools", "read")
		} else {
			args = append(args, "--no-tools")
		}
	}
	args = append(args, extensionArgs(c.cfg)...)
	for _, pair := range [][2]string{{"--provider", c.cfg.ProviderID}, {"--model", c.cfg.ModelID}, {"--thinking", c.cfg.ThinkingLevel}} {
		if pair[1] != "" {
			args = append(args, pair[0], pair[1])
		}
	}
	// Do not use CommandContext: only the supervisor may kill/reap the leader.
	cmd := exec.Command(c.cfg.PiPath, args...)
	cmd.Dir = c.cfg.WorkDir
	cmd.WaitDelay = time.Second
	env := make(map[string]string)
	for _, e := range os.Environ() {
		if k, v, ok := strings.Cut(e, "="); ok {
			env[k] = v
		}
	}
	c.sideChatEnv(env)
	for k, v := range c.cfg.Env {
		if !strings.HasPrefix(strings.ToUpper(k), "BOTSTEAM_SIDE_CHAT") {
			env[k] = v
		}
	}
	// These must win even over inherited/custom values. Other required provider
	// environment variables are intentionally preserved (and never logged).
	env["PI_CODING_AGENT_DIR"] = c.cfg.AgentDir
	env["BOTSTEAM_SYSTEM_PROMPT"] = c.cfg.SystemPrompt
	delete(env, "BOTSTEAM_MCP_CONFIG")
	delete(env, "BOTSTEAM_PLAN_CHALLENGE")
	if c.cfg.PlanningReady != nil {
		env["BOTSTEAM_PLAN_CHALLENGE"] = c.cfg.Env["BOTSTEAM_PLAN_CHALLENGE"]
	}
	codemodeEnv(c.cfg, env)
	if len(c.cfg.MCPSnapshot) > 0 {
		env["BOTSTEAM_MCP_CONFIG"] = filepath.Join(c.cfg.AgentDir, "botsteam-mcp.json")
	}
	// Probe is an explicit host-only operation, never inherited from the parent shell.
	delete(env, "BOTSTEAM_MCP_PROBE")
	if c.cfg.Env["BOTSTEAM_MCP_PROBE"] == "1" {
		env["BOTSTEAM_MCP_PROBE"] = "1"
	}
	// Sessions are fresh and ephemeral; inherited session roots must not reconnect runs.
	delete(env, "PI_CODING_AGENT_SESSION_DIR")
	env["NO_COLOR"], env["TERM"] = "1", "dumb"
	// The engine is pinned and bundled: Pi must not ask pi.dev for a newer model
	// catalog on every Run. Model requests are unaffected, and BotsTeam registers
	// its own grep/find, so Pi never needs to download rg or fd.
	env["PI_OFFLINE"] = "1"
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("open Pi stdin failed")
	}
	// Own the read end: exec.Cmd.Wait would close a StdoutPipe while
	// the reader is still draining an exiting child's last JSONL records.
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return errors.New("open Pi stdout failed")
	}
	cmd.Stdout, cmd.Stderr = childStdout, c.stderr
	supervisor, err := process.Start(cmd)
	_ = childStdout.Close()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return &Failure{Source: "process", Code: "process_start", text: "start Pi subprocess failed (check executable and workspace)", cause: err}
	}
	c.cmd, c.stdin, c.stdout = cmd, stdin, stdout
	c.supervisor = supervisor
	c.started = true
	c.runCtx, c.cancel = context.WithCancel(ctx)
	go c.readLoop()
	go c.supervise()
	return nil
}

func (c *Client) requestStop() { c.stopOnce.Do(func() { close(c.stopCh) }) }

func (c *Client) supervise() {
	ownerStop := false
	select {
	case <-c.runCtx.Done():
		ownerStop = true
		c.setRunError(c.runCtx.Err())
	case <-c.stopCh:
		ownerStop = true
	case <-c.readDone:
	}
	// A natural exit may have raced Close. Check the pinned local leader
	// before closing stdin or asking the supervisor to terminate its group.
	exitedBeforeStop := c.supervisor != nil && !c.supervisor.StillRunning()
	c.cancel()
	if c.closeWorkBuddy != nil {
		c.closeWorkBuddy()
	}
	_ = c.stdin.Close() // also interrupts a blocked command write
	stopTimeout := 6 * time.Second
	if c.transport != nil {
		stopTimeout = 10 * time.Second // network round trip + remote group stop + fenced receipt
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), stopTimeout)
	var cleanupErr, waitErr error
	if c.transport != nil {
		cleanupErr = c.transport.Stop(stopCtx)
		// A failed Stop is not followed by an unbounded Wait on a lost channel.
		if cleanupErr == nil {
			waitErr = c.transport.Wait()
		}
	} else {
		cleanupErr = c.supervisor.Stop(stopCtx)
		if cleanupErr == nil {
			waitErr = c.supervisor.Wait()
		}
	}
	stopCancel()
	c.stdoutClosing.Store(true)
	_ = c.stdout.Close()
	// Stop's deadline only bounds the caller's wait. A local supervisor still
	// owns its pinned process group. Publish its final receipt, not the timeout.
	if c.supervisor != nil && errors.Is(cleanupErr, context.DeadlineExceeded) {
		cleanupErr = c.supervisor.CleanupError()
		if cleanupErr == nil {
			waitErr = c.supervisor.Wait()
		}
	}
	if cleanupErr != nil {
		c.mu.Lock()
		c.cleanupErr = errors.Join(ErrCleanupUnknown, cleanupErr)
		c.mu.Unlock()
	}
	if waitErr != nil {
		failure := exitFailure(waitErr, c.stderr.String())
		if !ownerStop || exitedBeforeStop {
			c.setWireError(failure)
		} else {
			// Windows terminates a requested Job with exit 1; Unix uses a
			// signal. Neither is an unexpected result after an owned stop.
			c.setRunError(failure)
		}
	}
	<-c.readDone
	c.setRunError(processFailure(nil))
	close(c.doneCh)
}

func (c *Client) setRunError(err error) {
	c.mu.Lock()
	if c.runErr == nil {
		c.runErr = err
	}
	c.mu.Unlock()
}
func (c *Client) setWireError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalWireErr == nil {
		c.finalWireErr = err
	}
	if c.runErr == nil {
		c.runErr = err
	}
}

// FinalWireError must be checked after Close before recording a settled turn
// as successful. The process cleanup receipt and stream health are independent.
func (c *Client) FinalWireError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.finalWireErr
}

func (c *Client) processError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runErr != nil {
		return c.runErr
	}
	return processFailure(nil)
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	reader := bufio.NewReaderSize(c.stdout, 64<<10)
	for {
		raw, projected, err := readRPCRecord(reader)
		if err != nil {
			if errors.Is(err, io.EOF) || (c.stdoutClosing.Load() && (errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe))) {
				return
			}
			switch {
			case errors.Is(err, errRecordTooLarge):
				c.setWireError(&Failure{Source: core.PiFailureSourceTransport, Code: core.PiFailureCodeRecordTooLarge, text: errRecordTooLarge.Error(), cause: err})
			case errors.Is(err, errInvalidRecord):
				c.setWireError(&Failure{Source: "transport", Code: "invalid_stdout_record", text: errInvalidRecord.Error(), cause: err})
			default:
				c.setWireError(&Failure{Source: "transport", Code: "stdout_read_failed", text: "read Pi stdout failed", cause: err})
			}
			return
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var rec EventRecord
		if json.Unmarshal(raw, &rec) != nil || rec.Type == "" {
			c.setWireError(&Failure{Source: "transport", Code: "invalid_stdout_record", text: errInvalidRecord.Error()})
			return
		}
		if rec.Type == "agent_settled" {
			aborted, valid := wireSettled(raw)
			if !valid {
				c.setWireError(&Failure{Source: "transport", Code: "invalid_stdout_record", text: "invalid Pi settle receipt"})
				return
			}
			rec.settleAborted = aborted
		}
		rec.projectedEnd = projected
		rec.Raw = append([]byte(nil), raw...)
		received := time.Now()
		rec.Timestamp = received.UTC()
		if rec.Type == "message_update" && !c.firstTextObserved && c.firstPromptID.Load() != nil && c.observer != nil && c.observer.FirstText != nil && visibleTextDelta(rec.Raw) {
			c.firstTextObserved = true
			c.observer.FirstText(received)
		}
		if rec.Type == "response" && rec.ID != "" {
			if id := c.firstPromptID.Load(); id != nil && rec.ID == *id && rec.Success && c.observer.Ack != nil {
				c.observer.Ack(received)
			}
			c.mu.Lock()
			if ch, ok := c.pending[rec.ID]; ok {
				delete(c.pending, rec.ID)
				ch <- &rec
			}
			c.mu.Unlock()
		}
		if rec.Type == "extension_ui_request" {
			go c.handleExtensionUI(rec)
		}
		c.trackResult(rec)
		c.subMu.RLock()
		for ch, reliable := range c.subscribers {
			if reliable {
				// Run pumps persist tool/settle events; losing one would corrupt
				// observed changed_files and review decisions. Backpressure is
				// safe because the pump drains until after it unsubscribes.
				c.enqueueReliable(ch, rec)
				continue
			}
			select {
			case ch <- rec:
			default:
			}
		}
		c.subMu.RUnlock()
	}
}

func (c *Client) handleExtensionUI(rec EventRecord) {
	var req UIRequest
	if json.Unmarshal(rec.Raw, &req) != nil || req.ID == "" {
		return
	}
	if req.Method == "notify" {
		return
	} // read-only native notifications do not accept a response
	ctx, cancel := context.WithTimeout(c.runCtx, c.cfg.ApprovalTimeout)
	defer cancel()
	response := map[string]any{"type": "extension_ui_response", "id": req.ID}
	if req.Method == "confirm" {
		approved := false
		if c.cfg.ApprovalHandler != nil {
			select {
			case c.uiSem <- struct{}{}:
				answer := make(chan bool, 1)
				go func() {
					defer func() { <-c.uiSem }()
					ok, err := c.cfg.ApprovalHandler(ctx, req)
					answer <- ok && err == nil
				}()
				select {
				case approved = <-answer:
				case <-ctx.Done():
				}
			default: // only one outstanding callback, even if it ignores cancellation
			}
		}
		response["confirmed"] = approved && ctx.Err() == nil
	} else {
		// A boolean approval cannot supply an input/select/editor value. Never
		// synthesize one, and never treat an unknown method as confirmation.
		response["cancelled"] = true
	}
	_ = c.SendRaw(response)
}

func (c *Client) SendRaw(record any) error {
	if c.sideChat != nil {
		return ErrSideChatProof
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.cfg.CommandTimeout)
	defer cancel()
	return c.send(ctx, record, nil)
}

func (c *Client) Call(ctx context.Context, cmdType string, extra map[string]any, timeouts ...time.Duration) (*EventRecord, error) {
	return c.call(ctx, cmdType, extra, nil, timeouts...)
}

func (c *Client) call(ctx context.Context, cmdType string, extra map[string]any, beforeWrite func() error, timeouts ...time.Duration) (*EventRecord, error) {
	if c.sideChat != nil {
		if err := c.sideChat.checkCommand(cmdType, extra); err != nil {
			return nil, err
		}
	}
	if cmdType == "prompt" || cmdType == "steer" || cmdType == "follow_up" {
		if err := c.checkPlanningReady(); err != nil {
			return nil, err
		}
	}
	timeout := c.cfg.CommandTimeout
	if len(timeouts) > 0 && timeouts[0] > 0 {
		timeout = timeouts[0]
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	id := fmt.Sprintf("req_%d", atomic.AddUint64(&c.seq, 1))
	ch := make(chan *EventRecord, 1)
	c.mu.Lock()
	if c.closed.Load() || !c.started {
		c.mu.Unlock()
		return nil, errors.New("Pi client is not running")
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if err := c.send(ctx, commandEnvelope{ID: id, Type: cmdType, Extra: extra}, beforeWrite); err != nil {
		return nil, err
	}
	var resp *EventRecord
	select {
	case resp = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.doneCh:
		select {
		case resp = <-ch:
		default:
			return nil, c.processError()
		}
	}
	if !resp.Success {
		// Provider errors can contain keys, URLs, headers, or shell output. Keep
		// these out of returned errors rather than attempting partial redaction.
		if cmdType == "set_model" && core.IsACPProvider(c.cfg.ProviderID) {
			return resp, acpModelFailure(resp.Error)
		}
		return resp, providerFailure(resp.Error, "agent", fmt.Sprintf("Pi RPC %s failed", cmdType))
	}
	return resp, nil
}

func (c *Client) GetState(ctx context.Context) (*State, error) {
	r, err := c.Call(ctx, "get_state", nil)
	if err != nil {
		return nil, err
	}
	if p := c.sideChat; p != nil {
		p.mu.Lock()
		p.consumed = true // session_start must finish before get_state
		ready := p.ready && p.ctx.Err() == nil
		p.mu.Unlock()
		if !ready {
			return nil, ErrSideChatProof
		}
	}
	var s State
	if err = json.Unmarshal(r.Data, &s); err != nil {
		return nil, errors.New("invalid Pi state response")
	}
	return &s, nil
}
func (c *Client) GetAvailableModels(ctx context.Context) ([]ModelInfo, error) {
	r, err := c.Call(ctx, "get_available_models", nil)
	if err != nil {
		return nil, err
	}
	var data struct {
		Models []ModelInfo `json:"models"`
	}
	if err = json.Unmarshal(r.Data, &data); err != nil {
		return nil, errors.New("invalid Pi models response")
	}
	return data.Models, nil
}
func (c *Client) GetAvailableThinkingLevels(ctx context.Context) ([]string, error) {
	r, err := c.Call(ctx, "get_available_thinking_levels", nil)
	if err != nil {
		return nil, err
	}
	var data struct {
		Levels []string `json:"levels"`
	}
	if json.Unmarshal(r.Data, &data) != nil {
		return nil, errors.New("invalid Pi thinking levels response")
	}
	return data.Levels, nil
}

func (c *Client) GetSessionStats(ctx context.Context) (*SessionStats, error) {
	r, err := c.Call(ctx, "get_session_stats", nil)
	if err != nil {
		return nil, err
	}
	return decodeSessionStats(r.Data)
}

func decodeSessionStats(raw json.RawMessage) (*SessionStats, error) {
	var s SessionStats
	var wire struct {
		Tokens map[string]json.RawMessage `json:"tokens"`
	}
	if json.Unmarshal(raw, &s) != nil || json.Unmarshal(raw, &wire) != nil || wire.Tokens == nil {
		return nil, errors.New("invalid Pi session stats response")
	}
	for _, key := range []string{"input", "output", "cacheRead", "cacheWrite"} {
		value, ok := wire.Tokens[key]
		var n *int
		if !ok || json.Unmarshal(value, &n) != nil || n == nil || *n < 0 || int64(*n) > 1e12 {
			return nil, errors.New("invalid Pi session token counts")
		}
	}
	return &s, nil
}

func (c *Client) Compact(ctx context.Context, customInstructions ...string) (*CompactResult, error) {
	extra := map[string]any{}
	if len(customInstructions) > 0 && customInstructions[0] != "" {
		extra["customInstructions"] = customInstructions[0]
	}
	timeout := max(c.cfg.CommandTimeout, compactTimeout)
	r, err := c.Call(ctx, "compact", extra, timeout)
	if err != nil {
		return nil, compactError(r, err)
	}
	var res CompactResult
	if err := json.Unmarshal(r.Data, &res); err != nil {
		return nil, errors.New("invalid Pi compact response")
	}
	return &res, nil
}
func (c *Client) SetAutoCompaction(ctx context.Context, enabled bool) error {
	_, err := c.Call(ctx, "set_auto_compaction", map[string]any{"enabled": enabled})
	return err
}
func (c *Client) SetModelAndThinking(ctx context.Context, provider, modelID, thinkingLevel string) (*EffectiveSettings, error) {
	effective, _, err := c.setModelAndReadState(ctx, provider, modelID, thinkingLevel)
	return effective, err
}

func (c *Client) setModelAndReadState(ctx context.Context, provider, modelID, thinkingLevel string) (*EffectiveSettings, *State, error) {
	if modelID != "" {
		extra := map[string]any{"modelId": modelID}
		if provider != "" {
			extra["provider"] = provider
		}
		timeout := c.cfg.CommandTimeout
		if core.IsACPProvider(provider) && timeout == defaultTimeout {
			timeout = ACPModelTimeout + 5*time.Second // let the bridge report its own deadline
		}
		if _, err := c.Call(ctx, "set_model", extra, timeout); err != nil {
			return nil, nil, err
		}
	}
	levels, err := c.GetAvailableThinkingLevels(ctx)
	if err != nil {
		return nil, nil, err
	}
	level := c.runtimeThinking(provider, modelID, thinkingLevel, levels)
	if _, err := c.Call(ctx, "set_thinking_level", map[string]any{"level": level}); err != nil {
		return nil, nil, err
	}
	state, err := c.GetState(ctx)
	if err != nil {
		return nil, nil, err
	}
	if (modelID != "" && state.Model.ID != modelID) || (provider != "" && state.Model.Provider != provider) {
		return nil, nil, errors.New("Pi model/provider readback mismatch")
	}
	return &EffectiveSettings{ProviderID: state.Model.Provider, ModelID: state.Model.ID,
		ThinkingLevel: state.ThinkingLevel, Supported: levels,
		Clamped: thinkingLevel != "" && state.ThinkingLevel != thinkingLevel}, state, nil
}

// SubscribeEvents registers a lossy notification channel; full channels skip events.
func (c *Client) SubscribeEvents(ch chan EventRecord) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	c.subscribers[ch] = false
}

// SubscribeEventsReliable delivers every event in order. The subscriber must keep
// draining until UnsubscribeEvents returns, otherwise the reader blocks.
func (c *Client) SubscribeEventsReliable(ch chan EventRecord) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	c.subscribers[ch] = true
}
func (c *Client) UnsubscribeEvents(ch chan EventRecord) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	delete(c.subscribers, ch)
}

// Close always stops the owned group, even if stdout/its parent already exited.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed.Store(true)
	started := c.started
	c.mu.Unlock()
	if started {
		c.requestStop()
		wait := 6 * time.Second
		if c.cfg.TransportFactory != nil {
			wait = 12 * time.Second
		}
		select {
		case <-c.doneCh:
		case <-time.After(wait):
			return ErrCleanupUnknown
		}
	}
	c.mu.Lock()
	cleanupErr := c.cleanupErr
	c.mu.Unlock()
	if cleanupErr != nil {
		return cleanupErr
	}

	if c.tempDir != "" {
		removeCompiledEntry(c.tempDir)
		return os.RemoveAll(c.tempDir)
	}
	return nil
}

// WaitClosed joins teardown after Close's bounded wait expires. Callers owning
// persisted-session leases must not release them while shutdown is unfinished.
func (c *Client) WaitClosed(ctx context.Context) error {
	c.mu.Lock()
	started := c.started
	c.mu.Unlock()
	if !started {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.doneCh:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.cleanupErr
	}
}

// RunObserver must be installed before Start. Callbacks run on the wire goroutines.
type RunObserver struct {
	WriteStart, WriteComplete, Ack, FirstText func(time.Time)
	Queue                                     func(depth int, full bool, blocked time.Duration)
}

func (c *Client) SetRunObserver(o *RunObserver) { c.observer = o }

func visibleTextDelta(raw []byte) bool {
	if !bytes.Contains(raw, []byte(`"text_delta"`)) {
		return false
	}
	var update struct {
		Event struct{ Type, Delta string } `json:"assistantMessageEvent"`
	}
	return json.Unmarshal(raw, &update) == nil && update.Event.Type == "text_delta" && strings.TrimSpace(update.Event.Delta) != ""
}

func (c *Client) enqueueReliable(ch chan EventRecord, rec EventRecord) {
	if c.observer == nil || c.observer.Queue == nil {
		ch <- rec
		return
	}
	select {
	case ch <- rec:
		c.observer.Queue(len(ch), false, 0)
	default:
		start := time.Now()
		ch <- rec
		c.observer.Queue(cap(ch), true, time.Since(start))
	}
}

package piruntime

import (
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

const (
	defaultTimeout = 30 * time.Second
	maxRecordBytes = 8 * 1024 * 1024
)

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
	cfg        Config
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stderr     *safeBuffer
	supervisor *process.Supervisor
	transport  ProcessTransport
	cleanupErr error
	tempDir    string
	seq        uint64
	mu         sync.Mutex
	started    bool
	pending    map[string]chan *EventRecord
	runErr     error
	closed     atomic.Bool
	stopOnce   sync.Once
	stopCh     chan struct{}
	doneCh     chan struct{}
	readDone   chan struct{}
	writeSem   chan struct{}
	uiSem      chan struct{}
	runCtx     context.Context
	cancel     context.CancelFunc

	subMu       sync.RWMutex
	subscribers map[chan EventRecord]bool // true: reliable (never dropped)
	promptMu    sync.Mutex
	resultMu    sync.Mutex
	changed     chan struct{}
	prompted    bool
	settled     bool
	terminal    bool
	finalText   string
	finalErr    error
}

// ResolvePiPath only resolves executables; it never reads provider configuration.
func ResolvePiPath() string {
	if p := os.Getenv("BOTSTEAM_PI_PATH"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := os.Executable(); err == nil {
		d := filepath.Dir(p)
		for _, p := range []string{filepath.Join(d, "resources/pi-engine/pi"), filepath.Join(d, "../Resources/pi-engine/pi"), filepath.Join(d, "pi")} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	for _, p := range []string{"./resources/pi-engine/pi", "/opt/homebrew/bin/pi"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("pi"); err == nil {
		return p
	}
	return "pi"
}

func NewClient(cfg Config) (*Client, error) {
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
	if cfg.TransportFactory == nil {
		var err error
		tempDir, err = snapshotAgentConfig(cfg.AgentDir)
		if err != nil {
			return nil, err
		}
		cfg.AgentDir = tempDir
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
	return &Client{cfg: cfg, tempDir: tempDir, stderr: newSafeBuffer(128 * 1024),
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
		if err := os.MkdirAll(c.cfg.SessionDir, 0o700); err != nil {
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
	args := []string{"--mode", "rpc"}
	args = append(args, session...)
	args = append(args, "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--system-prompt", c.cfg.SystemPrompt, "--append-system-prompt", "")
	if c.cfg.ExtensionPath != "" {
		args = append(args, "-e", c.cfg.ExtensionPath)
	}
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
	for k, v := range c.cfg.Env {
		env[k] = v
	}
	// These must win even over inherited/custom values. Other required provider
	// environment variables are intentionally preserved (and never logged).
	env["PI_CODING_AGENT_DIR"] = c.cfg.AgentDir
	env["BOTSTEAM_SYSTEM_PROMPT"] = c.cfg.SystemPrompt
	delete(env, "BOTSTEAM_MCP_CONFIG")
	if len(c.cfg.MCPSnapshot) > 0 {
		env["BOTSTEAM_MCP_CONFIG"] = filepath.Join(c.cfg.AgentDir, "botsteam-mcp.json")
	}
	// Probe is an explicit host-only operation, never inherited from the parent shell.
	delete(env, "BOTSTEAM_MCP_PROBE")
	if c.cfg.Env["BOTSTEAM_MCP_PROBE"] == "1" {
		env["BOTSTEAM_MCP_PROBE"] = "1"
	}
	delete(env, "BOTSTEAM_MODEL_CATALOG")
	if c.cfg.Env["BOTSTEAM_MODEL_CATALOG"] == "1" {
		env["BOTSTEAM_MODEL_CATALOG"] = "1"
	}
	// Sessions are fresh and ephemeral; inherited session roots must not reconnect runs.
	delete(env, "PI_CODING_AGENT_SESSION_DIR")
	env["NO_COLOR"], env["TERM"] = "1", "dumb"
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("open Pi stdin failed")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return errors.New("open Pi stdout failed")
	}
	cmd.Stderr = c.stderr
	supervisor, err := process.Start(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return errors.New("start Pi subprocess failed (check executable and workspace)")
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
	select {
	case <-c.runCtx.Done():
		c.setRunError(c.runCtx.Err())
	case <-c.stopCh:
	case <-c.readDone:
	}
	c.cancel()
	_ = c.stdin.Close() // also interrupts a blocked command write
	stopTimeout := 2500 * time.Millisecond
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
	_ = c.stdout.Close()
	if cleanupErr != nil {
		c.mu.Lock()
		c.cleanupErr = errors.Join(ErrCleanupUnknown, cleanupErr)
		c.mu.Unlock()
	}
	if waitErr != nil {
		c.setRunError(fmt.Errorf("Pi subprocess terminated unsuccessfully: %w", waitErr))
	}
	<-c.readDone
	c.setRunError(errors.New("Pi subprocess exited"))
	close(c.doneCh)
}

func (c *Client) setRunError(err error) {
	c.mu.Lock()
	if c.runErr == nil {
		c.runErr = err
	}
	c.mu.Unlock()
}
func (c *Client) processError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runErr != nil {
		return c.runErr
	}
	return errors.New("Pi subprocess exited")
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 64*1024), maxRecordBytes)
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var rec EventRecord
		if json.Unmarshal(raw, &rec) != nil {
			c.setRunError(errors.New("invalid Pi JSONL record"))
			return
		}
		rec.Raw = append([]byte(nil), raw...)
		rec.Timestamp = time.Now().UTC()
		if rec.Type == "response" && rec.ID != "" {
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
				ch <- rec
				continue
			}
			select {
			case ch <- rec:
			default:
			}
		}
		c.subMu.RUnlock()
	}
	if err := scanner.Err(); err != nil {
		// Do not expose raw subprocess diagnostics or credential-bearing output.
		if errors.Is(err, bufio.ErrTooLong) {
			c.setRunError(errors.New("Pi stdout record exceeds 8 MiB limit"))
		} else {
			c.setRunError(errors.New("read Pi stdout failed"))
		}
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

func (c *Client) send(ctx context.Context, record any) error {
	b, err := json.Marshal(record)
	if err != nil {
		return errors.New("encode Pi command failed")
	}
	if len(b) >= maxRecordBytes {
		return errors.New("Pi command exceeds 8 MiB limit")
	}
	select {
	case c.writeSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.doneCh:
		return c.processError()
	}
	c.mu.Lock()
	stdin := c.stdin
	valid := c.started && !c.closed.Load()
	c.mu.Unlock()
	if !valid || stdin == nil {
		<-c.writeSem
		return errors.New("Pi client is not running")
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-c.writeSem }()
		_, err := stdin.Write(append(b, '\n'))
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			return errors.New("write Pi command failed")
		}
		return nil
	case <-ctx.Done():
		c.requestStop() // a partly written RPC stream cannot be reused safely
		return ctx.Err()
	case <-c.doneCh:
		return c.processError()
	}
}

func (c *Client) SendRaw(record any) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.cfg.CommandTimeout)
	defer cancel()
	return c.send(ctx, record)
}

func (c *Client) Call(ctx context.Context, cmdType string, extra map[string]any) (*EventRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.CommandTimeout)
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
	if err := c.send(ctx, commandEnvelope{ID: id, Type: cmdType, Extra: extra}); err != nil {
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
		return resp, fmt.Errorf("Pi RPC %s failed", cmdType)
	}
	return resp, nil
}

func (c *Client) GetState(ctx context.Context) (*State, error) {
	r, err := c.Call(ctx, "get_state", nil)
	if err != nil {
		return nil, err
	}
	var s State
	if json.Unmarshal(r.Data, &s) != nil {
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
	if json.Unmarshal(r.Data, &data) != nil {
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
	r, err := c.Call(ctx, "compact", extra)
	if err != nil {
		return nil, err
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
	if modelID != "" {
		extra := map[string]any{"modelId": modelID}
		if provider != "" {
			extra["provider"] = provider
		}
		if _, err := c.Call(ctx, "set_model", extra); err != nil {
			return nil, err
		}
	}
	levels, err := c.GetAvailableThinkingLevels(ctx)
	if err != nil {
		return nil, err
	}
	level := thinkingLevel
	if level == "" {
		level = "off"
	}
	found := false
	for _, l := range levels {
		if l == level {
			found = true
		}
	}
	if !found && len(levels) > 0 {
		level = levels[0]
	}
	if _, err := c.Call(ctx, "set_thinking_level", map[string]any{"level": level}); err != nil {
		return nil, err
	}
	state, err := c.GetState(ctx)
	if err != nil {
		return nil, err
	}
	if (modelID != "" && state.Model.ID != modelID) || (provider != "" && state.Model.Provider != provider) {
		return nil, errors.New("Pi model/provider readback mismatch")
	}
	return &EffectiveSettings{ProviderID: state.Model.Provider, ModelID: state.Model.ID,
		ThinkingLevel: state.ThinkingLevel, Supported: levels,
		Clamped: thinkingLevel != "" && state.ThinkingLevel != thinkingLevel}, nil
}

func (c *Client) notifyResultLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Prompt accepts only a new, accepted turn. Queued/steered prompts cannot be
// attributed to one FinalResult and are explicitly rejected by this client.
func (c *Client) Prompt(ctx context.Context, message string) (string, error) {
	c.promptMu.Lock()
	defer c.promptMu.Unlock()
	c.resultMu.Lock()
	if c.prompted && !c.settled {
		c.resultMu.Unlock()
		return "", errors.New("Pi already has an unsettled prompt")
	}
	c.prompted, c.settled, c.terminal = true, false, false
	c.finalText, c.finalErr = "", nil
	c.notifyResultLocked()
	c.resultMu.Unlock()
	r, err := c.Call(ctx, "prompt", map[string]any{"message": message})
	var data struct {
		Disposition string `json:"disposition"`
	}
	if err == nil && json.Unmarshal(r.Data, &data) != nil {
		err = errors.New("invalid Pi prompt response")
	}
	// Standalone releases use started; other Pi builds use accepted. Both mean
	// a new turn, unlike queued/steered prompts which must never be attributed here.
	if err == nil && data.Disposition != "accepted" && data.Disposition != "started" {
		err = errors.New("Pi prompt was not explicitly accepted (unsupported disposition)")
	}
	if err != nil {
		c.resultMu.Lock()
		c.finalErr, c.terminal = err, true
		c.notifyResultLocked()
		c.resultMu.Unlock()
		return data.Disposition, err
	}
	return "accepted", nil // normalized internal disposition across supported Pi builds
}

func (c *Client) Abort(ctx context.Context) error {
	_, err := c.Call(ctx, "abort", nil)
	return err
}

// WaitSettled waits for idle, not prompt acceptance and not delta text.
func (c *Client) WaitSettled(ctx context.Context) error {
	for {
		c.resultMu.Lock()
		settled, changed := c.settled, c.changed
		c.resultMu.Unlock()
		if settled {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.doneCh:
			return c.processError()
		case <-changed:
		}
	}
}

// assistantText reads complete authoritative messages, never streaming deltas.
func assistantText(raw json.RawMessage) (text string, assistant bool, err error) {
	var m struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stopReason"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", false, errors.New("invalid Pi message")
	}
	if m.Role != "assistant" {
		return "", false, nil
	}
	if m.StopReason == "error" || m.StopReason == "aborted" {
		return "", true, fmt.Errorf("Pi assistant stopped: %s", m.StopReason)
	}
	var plain string
	if json.Unmarshal(m.Content, &plain) == nil {
		return plain, true, nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if len(m.Content) == 0 || bytes.Equal(m.Content, []byte("null")) {
		return "", true, nil
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return "", true, errors.New("invalid Pi assistant content")
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			if b.Len()+len(block.Text) > maxRecordBytes {
				return "", true, errors.New("Pi result exceeds limit")
			}
			b.WriteString(block.Text)
		}
	}
	return b.String(), true, nil
}

func lastAssistant(messages []json.RawMessage) (string, bool, error) {
	// A previous turn's answer is not a fallback for the current user message.
	for i := len(messages) - 1; i >= 0; i-- {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(messages[i], &m) != nil {
			return "", false, errors.New("invalid Pi messages")
		}
		if m.Role == "user" {
			break
		}
		text, ok, err := assistantText(messages[i])
		if ok || err != nil {
			return text, ok, err
		}
	}
	return "", false, nil
}

func (c *Client) trackResult(rec EventRecord) {
	c.resultMu.Lock()
	defer c.resultMu.Unlock()
	if !c.prompted {
		return
	}
	switch rec.Type {
	case "message_end":
		var e struct {
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(rec.Raw, &e) == nil && len(e.Message) > 0 {
			text, ok, err := assistantText(e.Message)
			if ok || err != nil {
				c.finalText, c.finalErr = text, err
			}
		}
	case "agent_end":
		var e struct {
			Messages []json.RawMessage `json:"messages"`
			Error    json.RawMessage   `json:"error"`
		}
		if json.Unmarshal(rec.Raw, &e) != nil {
			c.finalErr = errors.New("invalid Pi agent_end")
		} else if len(e.Error) > 0 && !bytes.Equal(e.Error, []byte("null")) {
			c.finalErr = errors.New("Pi agent failed")
		} else if text, ok, err := lastAssistant(e.Messages); ok || err != nil {
			c.finalText, c.finalErr = text, err
		}
		c.terminal = true
	case "agent_settled":
		c.settled = true
	default:
		return
	}
	c.notifyResultLocked()
}

// FinalResult waits for terminal/idle state, then returns the final complete
// assistant message. get_messages is used only when terminal text is absent.
func (c *Client) FinalResult(ctx context.Context) (string, error) {
	for {
		c.resultMu.Lock()
		prompted, ready, text, err, changed := c.prompted, c.terminal || c.settled, c.finalText, c.finalErr, c.changed
		c.resultMu.Unlock()
		if !prompted {
			return "", errors.New("Pi has no prompt result")
		}
		if ready {
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(text) != "" {
				return text, nil
			}
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-c.doneCh:
			return "", c.processError()
		case <-changed:
		}
	}
	r, err := c.Call(ctx, "get_messages", nil)
	if err != nil {
		return "", err
	}
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(r.Data, &data) != nil {
		return "", errors.New("invalid Pi messages response")
	}
	text, ok, err := lastAssistant(data.Messages)
	if err != nil {
		return "", err
	}
	if !ok || strings.TrimSpace(text) == "" {
		return "", errors.New("Pi has no final assistant text")
	}
	c.resultMu.Lock()
	c.finalText = text
	c.resultMu.Unlock()
	return text, nil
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
		wait := 3 * time.Second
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

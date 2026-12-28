package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"botsteam/internal/piruntime"
	"botsteam/internal/safefile"
	"botsteam/internal/sshmcp"
)

type bridge struct {
	m          *Manager
	cfg        piruntime.Config
	rewrite    func(string) string
	release    func()
	proc       *agentProc
	browser    *stdioMCPServer // fixed for this AGY process
	browserErr error

	inR    *io.PipeReader // Pi commands from the client
	inW    *io.PipeWriter
	outR   *io.PipeReader // Pi events to the client
	outW   *io.PipeWriter
	wmu    sync.Mutex
	toolMu sync.Mutex // order native start/end events and local receipt reconciliation

	sessionID string
	resumed   bool
	fresh     bool // one clean startup after an unusable native resume
	sidecar   string

	mu           sync.Mutex
	model        string
	modelOption  bool
	models       []Model
	active       bool
	turnCtx      context.Context
	turnCancel   context.CancelFunc
	lastProgress time.Time
	asking       bool
	text         strings.Builder
	heldBanner   bool
	messageOpen  bool
	tools        map[string]*toolState
	last         json.RawMessage // last completed assistant message
	toolDenial   string          // most recent denied tool in this turn (fixed code)
	compacting   bool            // a native /compact turn is running; its updates never become chat output
	compactText  strings.Builder // bounded text agy reported for the /compact turn

	stopOnce sync.Once
	stopErr  error
	done     chan struct{}

	usage    sessionUsage // this session's token usage, read from agy's local records
	prompted bool         // under mu: a prompt reached agy in this bridge

	// Mid-turn steering: agy (>= 1.5.0) answers an open session/prompt with
	// end_turn when another prompt arrives and carries the same turn on under
	// it. sendMu orders prompt writes; steers (under mu) are in flight, FIFO.
	sendMu      sync.Mutex
	steers      []*steerPrompt
	steerClosed bool

	askMu sync.Mutex // one native question at a time
	asked int        // under askMu: native questions asked in this bridge
}

type sessionSidecar struct {
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
}

func (m *Manager) open(ctx context.Context, cfg piruntime.Config, rewrite func(string) string) (*bridge, error) {
	if err := validateTransportMode(cfg); err != nil {
		return nil, err
	}
	ssh := cfg.ACPRemoteSocket != ""
	if ssh && !supportsSSHHost(m.host()) {
		return nil, errSSHACPHost
	}
	m, release, err := m.leaseAccountForRuntime(ctx, false)
	if err != nil {
		return nil, err
	}
	m.root().noteSessionAccount(sessionKey(cfg.SessionDir, cfg.SessionID), m.accountID)
	// The Browser panel endpoint replaces the headless browser: no Chrome/npm
	// preparation and no second browser process for this Run.
	wantBrowser := !ssh && !cfg.ACPBrowserDisabled && !cfg.ACPResumeOnly && cfg.ACPBrowserSocket == "" && acpBrowserAllowed(cfg.Env)
	var browserRuntime headlessRuntime
	var browserErr error
	var headlessDone chan struct{}
	var cancelHeadless context.CancelFunc
	if wantBrowser {
		var headlessCtx context.Context
		headlessCtx, cancelHeadless = context.WithCancel(ctx)
		defer cancelHeadless()
		headlessDone = make(chan struct{})
		go func() {
			defer close(headlessDone)
			browserRuntime, browserErr = m.root().prepareHeadless(headlessCtx, cfg.WorkDir)
		}()
	}
	var resumeErr error
	retriedOpen := false
	for {
		b := &bridge{m: m, cfg: cfg, rewrite: rewrite, fresh: resumeErr != nil, tools: map[string]*toolState{}, done: make(chan struct{})}
		b.inR, b.inW = io.Pipe()
		b.outR, b.outW = io.Pipe()
		b.reportStartupPhase("spawning_process")
		if b.proc, err = m.startMode(ctx, cfg.WorkDir, b.handle, startOptions{ssh: ssh, localTools: !ssh && !cfg.ACPResumeOnly, coordinator: cfg.ACPCoordinatorSocket != "", delivery: cfg.ACPDeliverySocket != "", elicitation: b.asksUser(), onPhase: b.reportStartupPhase}); err != nil {
			if headlessDone != nil {
				cancelHeadless()
				<-headlessDone
			}
			release()
			return nil, errors.Join(resumeErr, err)
		}
		if headlessDone != nil {
			<-headlessDone
			cancelHeadless()
			headlessDone = nil
		}
		if wantBrowser {
			b.browserErr = browserErr
			if browserErr == nil && b.proc.appendPrompt {
				browserRuntime.seatbelt = m.managed() && m.host() == "darwin"
				server := browserRuntime.server(b.proc.tmp)
				b.browser = &server
			} else if browserErr == nil {
				b.browserErr = errors.New("update Antigravity to receive ACP browser instructions")
			}
		}
		if err = b.openSession(ctx); err != nil {
			// session/new may already have succeeded before saving its sidecar failed.
			b.shutdown()
			// Keep the same account lease, but never overlap process trees or replay a prompt.
			if resumeErr == nil && !cfg.ACPResumeOnly && b.stopErr == nil && ctx.Err() == nil && m.suspension() == nil {
				// Both new and resume fetch upstream metadata. Retry a stalled
				// open before giving up the saved session, never a sent prompt.
				if !retriedOpen && b.sessionID == "" && errors.Is(err, context.DeadlineExceeded) {
					retriedOpen = true
					continue
				}
				if errors.Is(err, errResumeFailed) {
					resumeErr = err
					continue
				}
			}
			release()
			return nil, errors.Join(err, resumeErr, b.stopErr)
		}
		b.release = release
		go b.serve()
		return b, nil
	}
}

// --- ProcessTransport ---

func (b *bridge) Stdin() io.WriteCloser { return b.inW }
func (b *bridge) Stdout() io.ReadCloser { return b.outR }
func (b *bridge) Wait() error           { <-b.done; return nil }
func (b *bridge) Stop(context.Context) error {
	b.shutdown()
	<-b.done
	return b.stopErr // agy's process group must really be gone
}

func (b *bridge) shutdown() {
	b.stopOnce.Do(func() {
		b.proc.revokeSSHSession()
		b.mu.Lock()
		if b.turnCancel != nil {
			b.turnCancel()
		}
		b.mu.Unlock()
		if b.sessionID != "" {
			_ = b.proc.conn.Notify("session/cancel", map[string]string{"sessionId": b.sessionID})
			if b.proc.close { // agy revives open sessions on the shared profile's next launch; closed ones still resume
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = b.proc.conn.Call(ctx, "session/close", map[string]string{"sessionId": b.sessionID}, nil)
				cancel()
			}
		}
		b.stopErr = b.proc.stop()
		_ = b.inR.Close()
		_ = b.outW.Close()
		// stop installs a quarantine lease before this Run releases its own
		// reservation if the process tree was not confirmed empty.
		if b.release != nil {
			b.release()
		}
		close(b.done)
	})
}

// --- session continuity ---

// The engine continues a chat only when a Pi JSONL exists for its session ID,
// so the bridge keeps a header-only JSONL plus a sidecar with agy's session ID.
func (b *bridge) sessionFiles() (string, error) {
	if b.cfg.SessionDir == "" || b.cfg.SessionID == "" {
		return "", nil
	}
	file := b.cfg.SessionFile
	if file == "" { // like Pi's --session-id: reuse this ID's file in the dir
		if entries, err := os.ReadDir(b.cfg.SessionDir); err == nil {
			for _, e := range entries {
				if e.Type().IsRegular() && strings.HasSuffix(e.Name(), "_"+b.cfg.SessionID+".jsonl") {
					file = filepath.Join(b.cfg.SessionDir, e.Name())
				}
			}
		}
	}
	if file == "" {
		if b.cfg.ACPResumeOnly {
			return "", ErrNoSessionToCompact
		}
		file = filepath.Join(b.cfg.SessionDir, time.Now().UTC().Format("2006-01-02T15-04-05-000Z")+"_"+b.cfg.SessionID+".jsonl")
	}
	if err := piruntime.EnsureSessionDirectory(filepath.Dir(file)); err != nil {
		return "", err
	}
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		if b.cfg.ACPResumeOnly {
			return "", ErrNoSessionToCompact
		}
		header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": b.cfg.SessionID, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "cwd": b.cfg.WorkDir})
		if err = safefile.CreatePrivateFile(file, append(header, '\n')); err != nil {
			return "", err
		}
	}
	return b.m.sidecarPath(file), nil
}

const coordinatorDispatchHint = `Use this Run's botsteam-coordinator MCP for team coordination.
- When the owner, deliverable and acceptance are clear, dispatch the next batch in one call now. Use exact member IDs from team_directory; only call team_list if needed. Pass the goal, relevant evidence/constraints and a checkable outcome, not the full discussion. Don't do the specialist's investigation or reread history unless a missing fact changes the scope, owner or dependency.
- For a single task use delegate_task; for multiple tasks use delegate_tasks with a stable plan_id and unique keys. Put shared repo paths, build commands or settled contracts once in shared_context so parallel shards share them without re-reading the same docs; declare disjoint relative owned_paths on concurrent write tasks so write-scope conflicts are caught upfront. Use depends_on only for keys in this batch: if architecture needs design, put "depends_on":["ux_design"] on architecture. Omit it when the work is independent. dependency_task_ids accepts completed children of this coordinator root or completed deliverables from an earlier settled turn in this exact conversation (never pending, failed, or other-conversation tasks).
- If Antigravity's wrapper advertises toolSummary, include it as a short top-level string, separate from the plan's summary. Keep any pre-call update to one short sentence alongside the tool call; don't send a separate plan preview. Only say work was dispatched after an acceptance receipt. If validation rejects the plan, correct the reported fields rather than replan the work. After a successful delegation or workflow_run, end this turn; BotsTeam resumes you with the deliveries.`

var errResumeFailed = errors.New("Antigravity could not restore the session")

func (b *bridge) openSession(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.cfg.ACPCoordinatorSocket != "" && !b.proc.appendPrompt {
		return errors.New("ACP coordination requires systemPrompt.append support")
	}
	if b.cfg.ACPRemoteSocket != "" && !b.proc.appendPrompt {
		return errors.New("SSH ACP requires systemPrompt.append support")
	}
	sidecar, err := b.sessionFiles()
	if err != nil {
		return err
	}
	b.sidecar = sidecar
	agyMeta := map[string]any{}
	appendPrompt := b.cfg.SystemPrompt
	servers := []stdioMCPServer{}
	eagerCount := 0
	if b.cfg.ACPRemoteSocket != "" {
		server, err := sshServer(b.cfg.ACPRemoteSocket)
		if err != nil {
			return err
		}
		servers = append(servers, server)
	} else if b.cfg.ACPBrowserSocket != "" {
		server, err := browserServer(b.cfg.ACPBrowserSocket)
		if err != nil {
			return err
		}
		servers = append(servers, server)
		appendPrompt = strings.TrimSpace(appendPrompt + "\n\n" + panelBrowserHint)
	} else if b.browser != nil {
		// Browser setup is selected by this transport, not by a user setting.
		appendPrompt = strings.TrimSpace(appendPrompt + "\n\n" + headlessHint)
		servers = append(servers, *b.browser)
	} else {
		appendPrompt += unavailableBrowserHint(b.browserErr)
	}
	if b.cfg.ACPRemoteSocket == "" {
		if socket := b.cfg.ACPHostShellSocket; runtime.GOOS == "darwin" && socket != "" && !b.cfg.ACPResumeOnly && b.cfg.Env["BOTSTEAM_READ_ONLY"] != "1" && b.cfg.Env["BOTSTEAM_REVIEW_ONLY"] != "1" {
			if !privateDir(filepath.Dir(socket)) {
				return errors.New("private HostShell socket directory required")
			}
			server, err := socketServer(socket, sshmcp.HostShellServerName, coordinatorRelayCommand)
			if err != nil {
				return err
			}
			servers = append(servers, server)
			appendPrompt += "\n\n" + hostShellHint
		}
		// Request direct interactive tools on new and resumed sessions, before
		// adding lazy project servers or the larger coordination catalogs.
		eagerCount = len(servers)
		servers = append(servers, projectMCPServers(b.cfg.MCPSnapshot)...) // the project's own MCP, handed to agy as-is
	}
	if b.cfg.ACPCoordinatorSocket != "" {
		server, err := coordinatorServer(b.cfg.ACPCoordinatorSocket)
		if err != nil {
			return err
		}
		servers = append(servers, server)
		appendPrompt += "\n\n" + coordinatorDispatchHint
	}
	if b.cfg.ACPDeliverySocket != "" {
		server, err := memberServer(b.cfg.ACPDeliverySocket)
		if err != nil {
			return err
		}
		servers = append(servers, server)
		appendPrompt += "\n\n" + b.memberHint()
	}
	if b.proc.appendPrompt && strings.TrimSpace(appendPrompt) != "" {
		agyMeta["systemPrompt"] = map[string]string{"append": appendPrompt}
	}
	// Since agy 1.5.26 lazy MCP requires local schema reads and call_mcp_tool,
	// neither permitted by the SSH guard. SSH sessions attach only our bound
	// servers; request their direct tools on both new and resumed sessions.
	if b.cfg.ACPRemoteSocket != "" {
		eagerCount = len(servers)
	}
	if eagerCount > 0 {
		names := make([]string, eagerCount)
		for i, server := range servers[:eagerCount] {
			names[i] = server.Name
		}
		agyMeta["eagerMcpServers"] = names
	}
	params := func(extra map[string]any) map[string]any {
		p := map[string]any{"cwd": b.cfg.WorkDir, "mcpServers": servers}
		if len(agyMeta) > 0 {
			p["_meta"] = map[string]any{"antigravity": agyMeta}
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	var res newSessionResult
	if len(servers) > 0 {
		b.reportStartupPhase("waiting_mcp")
	}
	if prev := b.readSidecar(); !b.fresh && prev.SessionID != "" && prev.CWD == b.cfg.WorkDir && b.proc.resume {
		b.reportStartupPhase("resuming_session")
		resumeCtx, cancel := context.WithTimeout(ctx, b.m.root().sessionTimeout)
		err = b.proc.conn.Call(resumeCtx, "session/resume", params(map[string]any{"sessionId": prev.SessionID}), &res)
		cancel()
		if err != nil {
			if errors.Is(err, ErrSuspended) {
				return err
			}
			if failure := b.creditFailure(err); failure != nil {
				return failure
			}
			if authRequired(err) {
				return ErrNotSignedIn
			}
			return fmt.Errorf("%w: session/resume: %w", errResumeFailed, startupFailure(err))
		}
		b.mu.Lock()
		b.sessionID = prev.SessionID
		b.mu.Unlock()
		b.resumed = true
	}
	if b.sessionID == "" && b.cfg.ACPResumeOnly {
		// Never create a native session or overwrite this chat's resume pointer.
		return ErrNoSessionToCompact
	}
	if b.sessionID == "" {
		b.reportStartupPhase("creating_session")
		res = newSessionResult{}
		newCtx, cancel := context.WithTimeout(ctx, b.m.root().sessionTimeout)
		err = b.proc.conn.Call(newCtx, "session/new", params(nil), &res)
		cancel()
		if err != nil {
			if failure := b.creditFailure(err); failure != nil {
				return failure
			}
			if authRequired(err) {
				return ErrNotSignedIn
			}
			return fmt.Errorf("Antigravity could not open a session: session/new: %w", startupFailure(err))
		}
		if !safeSessionID.MatchString(res.SessionID) {
			return errors.New("Antigravity returned an invalid session ID")
		}
		b.mu.Lock()
		b.sessionID = res.SessionID
		b.mu.Unlock()
	}
	if err := b.proc.bindSSHSession(b.sessionID, b.cfg.ACPCoordinatorSocket != "", b.cfg.ACPDeliverySocket != ""); err != nil {
		return fmt.Errorf("bind native SSH session: %w", err)
	}
	b.models = res.models()
	if len(b.models) == 0 {
		b.models = b.m.readProbe().Models
	}
	current, option := res.modelOption()
	b.modelOption = option
	if res.Models.CurrentModelID != "" {
		current = res.Models.CurrentModelID
	}
	// agy can advertise a current model before binding it to the executor.
	// Leave an explicit selection unconfirmed until the native write succeeds.
	if b.cfg.ModelID == "" {
		b.model = current
	} else if b.cfg.ACPResumeOnly {
		if option && res.confirmsModel(b.cfg.ModelID) {
			b.model = b.cfg.ModelID
		} else {
			b.model = current
		}
	}
	if (b.resumed || b.fresh) && b.cfg.ModelID != "" && b.model != b.cfg.ModelID {
		b.reportStartupPhase("confirming_model")
		if err := b.setModel(ctx, b.cfg.ModelID); err != nil {
			var failure *piruntime.Failure
			if !b.resumed || (errors.As(err, &failure) && failure.Code == "quota") || errors.Is(err, ErrSuspended) || errors.Is(err, ErrNotSignedIn) {
				return err
			}
			return fmt.Errorf("%w: %w", errResumeFailed, err)
		}
	}
	if !b.resumed && b.sidecar != "" {
		raw, _ := json.Marshal(sessionSidecar{SessionID: b.sessionID, CWD: b.cfg.WorkDir})
		if err = writeFileAtomic(b.sidecar, raw); err != nil {
			return err
		}
	}
	return nil
}

// Some agy versions use the same RPC code for credit exhaustion and
// authentication. Check the specific diagnosis before the generic code.
func (b *bridge) creditFailure(err error) *piruntime.Failure {
	var rpc *RPCError
	if !errors.As(err, &rpc) {
		return nil
	}
	raw := rpc.Message + " " + string(rpc.Data)
	if !strings.Contains(strings.ToLower(raw), piruntime.LowAICredits) {
		return nil
	}
	diagnostic := classify(raw, false)
	b.m.noteLimit(diagnostic)
	return piruntime.ACPModelFailure(diagnostic)
}

// ACP error messages and data can contain request content and credentials.
func startupFailure(err error) error {
	var rpc *RPCError
	if errors.As(err, &rpc) {
		return fmt.Errorf("ACP error %d", rpc.Code)
	}
	return err
}

func (b *bridge) setModel(ctx context.Context, model string) error {
	b.mu.Lock()
	current := b.model
	b.mu.Unlock()
	if model != "" && model == current {
		return nil
	}
	listed := func(entry Model) bool { return entry.ID == model }
	if model == "" || (!b.modelOption && !slices.ContainsFunc(b.models, listed) && !slices.ContainsFunc(b.m.readProbe().Models, listed)) {
		return piruntime.ACPModelFailure(piruntime.ACPModelMissing)
	}
	ctx, cancel := context.WithTimeout(ctx, piruntime.ACPModelTimeout)
	defer cancel()
	var err error
	if b.modelOption {
		var result sessionConfig
		err = b.proc.conn.Call(ctx, "session/set_config_option", map[string]string{"sessionId": b.sessionID, "configId": "model", "value": model}, &result)
		if err == nil && !result.confirmsModel(model) {
			return piruntime.ACPModelFailure(piruntime.ACPModelMismatch)
		}
	} else {
		err = b.proc.conn.Call(ctx, "session/set_model", map[string]string{"sessionId": b.sessionID, "modelId": model}, nil)
	}
	if err != nil {
		if failure := b.creditFailure(err); failure != nil {
			return failure
		}
		var rpc *RPCError
		switch {
		case errors.Is(err, ErrSuspended), errors.Is(err, context.Canceled):
			return err
		case authRequired(err):
			return ErrNotSignedIn
		case errors.Is(err, context.DeadlineExceeded):
			return piruntime.ACPModelFailure(piruntime.ACPModelTimedOut)
		case errors.As(err, &rpc):
			return piruntime.ACPModelFailure(fmt.Sprintf("%s: %d", piruntime.ACPModelRejected, rpc.Code))
		default:
			return piruntime.ACPModelFailure(piruntime.ACPModelDisconnected)
		}
	}
	b.mu.Lock()
	b.model = model
	b.mu.Unlock()
	return nil
}

func (b *bridge) readSidecar() sessionSidecar {
	var s sessionSidecar
	if b.sidecar == "" {
		return s
	}
	if raw, err := os.ReadFile(b.sidecar); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	if !safeSessionID.MatchString(s.SessionID) {
		s.SessionID = ""
	}
	return s
}

// --- Pi side ---
func (b *bridge) emit(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	b.wmu.Lock()
	defer b.wmu.Unlock()
	_, _ = b.outW.Write(append(raw, '\n'))
}

func (b *bridge) respond(id, command string, data any, err error) {
	rec := map[string]any{"type": "response", "id": id, "command": command, "success": err == nil}
	if err != nil {
		rec["error"] = piruntime.RedactDiagnostic(err.Error())
	} else if data != nil {
		rec["data"] = data
	}
	b.emit(rec)
}

func (b *bridge) serve() {
	go func() {
		select {
		case <-b.proc.conn.done: // agy exited: end the Pi stream
			b.shutdown()
		case <-b.done:
		}
	}()
	sc := bufio.NewScanner(b.inR)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var cmd map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &cmd) != nil {
			continue
		}
		var id, kind string
		_ = json.Unmarshal(cmd["id"], &id)
		_ = json.Unmarshal(cmd["type"], &kind)
		b.command(id, kind, cmd)
	}
	b.shutdown()
}

func (b *bridge) command(id, kind string, cmd map[string]json.RawMessage) {
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(cmd[k], &s)
		return s
	}
	switch kind {
	case "get_state":
		b.mu.Lock()
		state := piruntime.State{Model: piruntime.ModelInfo{ID: b.model, Provider: ProviderID}, ThinkingLevel: "off", SessionID: b.sessionID, ACPResumed: b.resumed}
		b.mu.Unlock()
		b.respond(id, kind, state, nil)
	case "get_available_models":
		b.mu.Lock()
		out := make([]piruntime.ModelInfo, 0, len(b.models))
		for _, m := range b.models {
			out = append(out, piruntime.ModelInfo{ID: m.ID, Name: m.Name, Provider: ProviderID, SupportedThinkingLevels: []string{"off"}})
		}
		b.mu.Unlock()
		b.respond(id, kind, map[string]any{"models": out}, nil)
	case "get_available_thinking_levels":
		b.respond(id, kind, map[string]any{"levels": []string{"off"}}, nil)
	case "set_thinking_level", "set_auto_compaction":
		b.respond(id, kind, nil, nil)
	case "set_model":
		model := str("modelId")
		if p := str("provider"); p != "" && p != ProviderID {
			b.respond(id, kind, nil, errors.New(piruntime.ACPModelProvider))
			return
		}
		err := b.setModel(context.Background(), model)
		if errors.Is(err, ErrNotSignedIn) {
			err = errors.New(piruntime.ACPModelAuth)
		}
		b.respond(id, kind, nil, err)
	case "prompt":
		var images []piruntime.ImageContent
		_ = json.Unmarshal(cmd["images"], &images)
		b.startPrompt(id, str("message"), images)
	case "abort":
		b.mu.Lock()
		cancel := b.turnCancel
		b.mu.Unlock()
		if cancel != nil {
			cancel()
			_ = b.proc.conn.Notify("session/cancel", map[string]string{"sessionId": b.sessionID})
		}
		b.respond(id, kind, nil, nil)
	case "steer":
		b.steer(id, str("message"))
	case "get_session_stats":
		// Same shape as Pi, from agy's own local per-generation records, so the
		// engine's baseline, live refresh, cache rate and context meter apply.
		stats, err := b.sessionStats()
		b.respond(id, kind, stats, err)
	case "get_messages":
		b.mu.Lock()
		messages := []json.RawMessage{}
		if b.last != nil {
			messages = append(messages, b.last)
		}
		b.mu.Unlock()
		b.respond(id, kind, map[string]any{"messages": messages}, nil)
	case "compact":
		b.compact(id, str("customInstructions"))
	case "extension_ui_response":
		// no extension UI is ever requested
	default:
		b.respond(id, kind, nil, fmt.Errorf("unsupported command %q for Antigravity", kind))
	}
}

func (b *bridge) startPrompt(id, message string, images []piruntime.ImageContent) {
	b.mu.Lock()
	if b.active || b.compacting {
		b.mu.Unlock()
		b.respond(id, "prompt", nil, errors.New("Antigravity already has a running turn"))
		return
	}
	b.active, b.prompted = true, true
	ctx, cancel := context.WithCancelCause(context.Background())
	b.turnCtx, b.turnCancel = ctx, func() { cancel(nil) }
	b.lastProgress, b.asking = time.Now(), false
	b.steers, b.steerClosed = nil, false
	b.sendMu.Lock() // released once runPrompt has written this prompt: steers go after it
	b.text.Reset()
	b.heldBanner = false
	b.messageOpen = false
	b.tools = map[string]*toolState{}
	b.last = nil
	b.toolDenial = ""
	b.mu.Unlock()
	b.respond(id, "prompt", map[string]string{"disposition": "started"}, nil)
	go b.watchProgress(ctx, cancel)
	go func() {
		defer cancel(nil)
		b.runPrompt(ctx, message, images)
	}()
}

func (b *bridge) runPrompt(ctx context.Context, message string, images []piruntime.ImageContent) {
	if b.rewrite != nil {
		message = b.rewrite(message)
	}
	message = b.agyText(message)
	blocks := []map[string]any{{"type": "text", "text": message}}
	for _, img := range images {
		blocks = append(blocks, map[string]any{"type": "image", "mimeType": img.MIMEType, "data": img.Data})
	}
	before := b.m.lastStepIndex(b.sessionID)
	stopWatching := func() {}
	if b.readsCommandReceipts() {
		watch, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-watch.Done():
					return
				case <-ticker.C:
					b.reconcileCommands(watch, before)
				}
			}
		}()
		stopWatching = func() { cancel(); <-done }
	}
	b.emit(map[string]string{"type": "agent_start"})
	r := b.prompt(ctx, 0, blocks)
	// Each taken steer carries the turn on; the turn's outcome is the last one's.
	for k := 0; ; k++ {
		b.mu.Lock()
		if k >= len(b.steers) {
			b.steerClosed = true
			b.mu.Unlock()
			break
		}
		sp := b.steers[k]
		b.mu.Unlock()
		next := <-sp.done
		b.mu.Lock()
		taken := sp.taken
		if !taken && next.err == nil {
			sp.taken = true // agy still ran it after an abnormal end: record it late
		}
		b.mu.Unlock()
		if !taken && next.err == nil {
			// agy already streamed this steer's reply into b.text; emit only the
			// user delivery boundary so b.closeMessage() does not wipe finalText.
			b.emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": sp.wire}}}})
		}
		if taken || next.err == nil {
			r = next
		}
	}
	var res struct{ StopReason string }
	res.StopReason = r.stopReason
	err := r.err
	stopWatching()
	if errors.Is(err, context.Canceled) && context.Cause(ctx) == errNoProgress {
		err = errNoProgress
		_ = b.proc.conn.Notify("session/cancel", map[string]string{"sessionId": b.sessionID})
	}
	if errors.Is(err, errSuspendWoken) && ctx.Err() == nil {
		// Another Run on this account recorded a suspension: stop this agy turn
		// too instead of letting it keep calling the suspended account.
		_ = b.proc.conn.Notify("session/cancel", map[string]string{"sessionId": b.sessionID})
	}
	if b.readsCommandReceipts() {
		check, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		b.reconcileCommands(check, before)
		cancel()
	}
	if errors.Is(err, context.Canceled) {
		res.StopReason, err = "cancelled", nil
	}
	stop, errText := "stop", ""
	switch {
	case err != nil:
		var rerr *RPCError
		raw := err.Error()
		if errors.As(err, &rerr) {
			raw = rerr.Message + " " + string(rerr.Data)
		}
		stop, errText = "error", raw
	case res.StopReason == "cancelled":
		stop = "aborted"
	case res.StopReason == "refusal":
		stop, errText = "error", "refusal"
	}
	if stop != "aborted" && !errors.Is(err, ErrSuspended) {
		if logged := b.m.turnError(b.sessionID, before); logged != "" {
			stop = "error"
			if errText == "" {
				errText = logged
			} else {
				errText += "\n" + logged
			}
			if tosText(logged) {
				err = b.m.suspend()
			}
		}
	}
	b.mu.Lock()
	text, denial, held := b.text.String(), b.toolDenial, b.heldBanner
	b.mu.Unlock()
	if banner := inlineTurnError(text); banner != "" {
		text = ""
		if stop != "aborted" {
			stop, errText = "error", errText+"\n"+banner
			if tosText(banner) {
				err = b.m.suspend()
			}
		}
	} else if held && stop == "stop" {
		b.emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": text}})
	}
	msg := map[string]any{"role": "assistant", "stopReason": stop, "content": []map[string]string{{"type": "text", "text": text}}}
	if stop == "error" {
		if errors.Is(err, ErrSuspended) || err == errNoProgress {
			msg["errorMessage"] = err.Error()
		} else {
			classified := classify(errText, res.StopReason == "refusal")
			msg["errorMessage"] = classified
			if strings.HasPrefix(classified, "429 ") {
				b.m.noteLimit(classified)
			}
			if (strings.HasPrefix(classified, "404 ") || invalidThinkingSignature.MatchString(errText)) && b.sidecar != "" {
				// Drop the resume pointer after a 404 or a poisoned thinking block so
				// the next turn or fallback opens a clean native session (with the
				// chat recap) instead of retrying a session that cannot succeed.
				_ = os.Remove(b.sidecar)
			}
		}
	} else if ctx.Err() == nil && denial != "" && (stop == "aborted" || strings.TrimSpace(text) == "") {
		// Some agy versions finish normally after rejecting a tool without
		// producing text. Keep the host-side diagnostic, not a generic empty Pi result.
		stop = "error"
		msg["stopReason"], msg["botsteamAcpToolDenial"] = stop, denial
	}
	b.endTools()
	// Only an upstream end_turn confirms receipt of the actual sent text. A
	// local RPC acknowledgement, stream preview, refusal or cancellation does not.
	if (b.cfg.ACPCoordinatorSocket != "" || strings.Contains(message, "\n\nUser steering received during this task (JSON):\n")) && stop == "stop" && ctx.Err() == nil && res.StopReason == "end_turn" {
		b.emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": message}}}})
	}
	raw, _ := json.Marshal(msg)
	b.emit(map[string]any{"type": "message_end", "message": json.RawMessage(raw)})
	b.mu.Lock()
	b.messageOpen = false
	b.last = raw
	b.active = false
	b.turnCancel = nil
	b.mu.Unlock()
	b.emit(map[string]any{"type": "agent_end", "messages": []json.RawMessage{raw}})
	b.emit(map[string]string{"type": "agent_settled"})
}

// --- ACP side ---
// Notifications and requests can race the reply that establishes sessionID.
func (b *bridge) matchesSession(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return id != "" && id == b.sessionID
}

func (b *bridge) handle(method string, params json.RawMessage, reply func(any, *RPCError)) {
	switch method {
	case "session/update":
		b.update(params)
	case "session/request_permission":
		reply(b.permission(params), nil)
	case "elicitation/create":
		reply(b.elicit(params), nil)
	default:
		reply(nil, &RPCError{Code: -32601, Message: "method not supported by BotsTeam"})
	}
}

func (b *bridge) update(params json.RawMessage) {
	// Decode only the envelope here: `content` is a text block for message
	// chunks but an array of tool content for tool_call(_update). Typing it as
	// one shape made every content-bearing tool completion fail to decode.
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || !b.matchesSession(p.SessionID) {
		return
	}
	b.mu.Lock()
	active, compacting := b.active, b.compacting
	b.mu.Unlock()
	if compacting {
		// /compact is housekeeping: keep only its bounded result text, never chat output or tools.
		var chunk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if p.Update.SessionUpdate == "agent_message_chunk" && json.Unmarshal(p.Update.Content, &chunk) == nil && chunk.Type == "text" {
			b.mu.Lock()
			if b.compactText.Len() < 8192 {
				b.compactText.WriteString(chunk.Text)
			}
			b.mu.Unlock()
		}
		return
	}
	if !active {
		return // e.g. history replayed by session/resume
	}
	switch p.Update.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk":
		var chunk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(p.Update.Content, &chunk) != nil || chunk.Type != "text" || chunk.Text == "" {
			return
		}
		b.openMessage()
		kind := "text_delta"
		if p.Update.SessionUpdate == "agent_thought_chunk" {
			kind = "thinking_delta"
		} else {
			b.mu.Lock()
			// Hold only possible error banners until we can classify the whole
			// line. A credential can straddle multiple streamed chunks.
			candidate := b.text.Len() == 0 || b.heldBanner
			b.text.WriteString(chunk.Text)
			if candidate {
				chunk.Text = b.text.String()
				line := strings.TrimSpace(chunk.Text)
				b.heldBanner = len(chunk.Text) <= 2048 && !strings.ContainsRune(line, '\n') && (strings.HasPrefix(line, "⚠") || strings.HasPrefix(piruntime.LowAICredits, strings.ToLower(line)) || creditBanner.MatchString(line))
			}
			held := b.heldBanner
			b.mu.Unlock()
			if held {
				return
			}
		}
		b.emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": kind, "delta": chunk.Text}})
	case "tool_call", "tool_call_update":
		var u struct {
			Update acpToolCall `json:"update"`
		}
		if json.Unmarshal(params, &u) == nil && u.Update.ToolCallID != "" {
			b.tool(p.Update.SessionUpdate == "tool_call", u.Update)
		}
	case "plan":
		b.mu.Lock()
		b.lastProgress = time.Now()
		b.mu.Unlock()
		b.plan(params)
	}
}

func (b *bridge) openMessage() {
	b.mu.Lock()
	open := b.messageOpen
	b.lastProgress = time.Now()
	b.messageOpen = true
	// Model output proves earlier tool calls that omitted a terminal update are
	// no longer blocking generation; keep their receipt state for endTools().
	for _, st := range b.tools {
		if !st.ended {
			st.superseded = true
		}
	}
	b.mu.Unlock()
	if !open {
		b.emit(map[string]any{"type": "message_start", "message": map[string]string{"role": "assistant"}})
	}
}

// closeMessage ends the current assistant segment before a tool call.
func (b *bridge) closeMessage() {
	b.mu.Lock()
	if !b.messageOpen {
		b.mu.Unlock()
		return
	}
	b.messageOpen = false
	text := b.text.String()
	b.heldBanner = false
	b.text.Reset()
	b.mu.Unlock()
	b.emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]string{{"type": "text", "text": text}}}})
}

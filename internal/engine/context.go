package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

var (
	ErrContextBusy        = errors.New("chat is busy; wait for queued work and cleanup before compacting")
	ErrContextUnavailable = errors.New("persisted chat context unavailable")
	ErrContextUnsupported = errors.New("idle context compaction is not supported")
)

type chatCompaction struct {
	task   *core.Task
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// Project conversations share a fence even when switching Bots/models. Direct
// chats are independent per Bot. Empty conversation is a legacy submit request:
// conservatively fence it until the store binds its latest conversation.
func sameContextChat(a, b *core.Task) bool {
	if a.ProjectID != b.ProjectID || a.Channel != b.Channel {
		return false
	}
	if a.Channel == core.ChannelDirect {
		return a.AssignedEmployeeID == b.AssignedEmployeeID
	}
	return a.ConversationID == b.ConversationID || a.ConversationID == "" || b.ConversationID == ""
}

func (e *Engine) chatCompactingLocked(t *core.Task) bool {
	for _, c := range e.compactions {
		if sameContextChat(t, c.task) {
			return true
		}
	}
	return false
}

// Reading an idle meter never starts Pi and never derives context from cumulative
// billed tokens. ContextUsage remains Pi's absolute session-window snapshot.
func (e *Engine) GetTaskSessionStats(ctx context.Context, taskID string) (*piruntime.SessionStats, error) {
	e.mu.Lock()
	client := e.activeRuns[taskID]
	e.mu.Unlock()
	if client != nil {
		if stats, err := client.GetSessionStats(ctx); err == nil {
			return stats, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	raw, err := e.store.LatestContextUsage(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var stats piruntime.SessionStats
	if len(raw) == 0 || json.Unmarshal(raw, &stats) != nil {
		return nil, ErrContextUnavailable
	}
	return &stats, nil
}

func (e *Engine) CompactTask(ctx context.Context, taskID, instructions string) (*piruntime.CompactResult, error) {
	return e.compactIdleTask(ctx, taskID, instructions, "manual")
}

func (e *Engine) compactIdleTask(ctx context.Context, taskID, instructions, trigger string) (res *piruntime.CompactResult, result error) {
	e.mu.Lock()
	t, p, emp, plan, workDir, err := e.idleContextLocked(ctx, taskID)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	compactCtx, cancel := context.WithCancel(ctx)
	c := &chatCompaction{task: t, cancel: cancel, done: make(chan struct{})}
	if e.compactions == nil {
		e.compactions = map[string]*chatCompaction{}
	}
	e.compactions[t.ID] = c
	e.mu.Unlock()

	var client *piruntime.Client
	var setup RunSetup
	var temporaryRoot string
	defer func() {
		cancel()
		var closeErr error
		if client != nil {
			closeErr = client.Close()
			if errors.Is(closeErr, piruntime.ErrCleanupUnknown) {
				// Close has a bounded wait. Do not release the chat while a local
				// process could still append to the exact same JSONL.
				_ = client.WaitClosed(context.Background())
				closeErr = client.Close()
			}
		}
		if setup.Cleanup != nil {
			setup.Cleanup()
		}
		if temporaryRoot != "" {
			_ = os.RemoveAll(temporaryRoot)
		}
		result = errors.Join(result, closeErr)
		e.mu.Lock()
		c.err = result
		if !errors.Is(closeErr, piruntime.ErrCleanupUnknown) {
			delete(e.compactions, t.ID)
		} // unknown cleanup stays fenced, rather than risking corrupt history
		close(c.done)
		e.signalLocked()
		e.mu.Unlock()
	}()

	var managed *core.ExecutionTarget
	if !emp.IsACPEmployee() && !remoteProject(p) && t.ConversationID != "" {
		selected, err := e.store.ConversationExecution(compactCtx, p.ID, t.ConversationID)
		if err != nil {
			return nil, err
		}
		if selected.Mode == "closed" {
			return nil, store.ErrExecutionClosed
		}
		if selected.Ref.BindingID != "" {
			if !e.ManagedExecutionAvailable() {
				return nil, store.ErrExecutionBroker
			}
			managed, err = e.ResolveViewTarget(compactCtx, p.ID, t.ConversationID, selected.Ref)
			if err != nil {
				return nil, err
			}
			p.RootPath = managed.Root
		}
	}
	root := p.RootPath
	remote := remoteProject(p)
	acpChat := emp.IsACPEmployee()
	if acpChat && (remote || core.IsDirectorylessProject(p)) {
		// Only a local project chat keeps one stable native agy session to resume.
		return nil, fmt.Errorf("%w: Antigravity compaction is only available in local project chats", ErrContextUnsupported)
	}
	if acpChat && strings.TrimSpace(instructions) != "" {
		// agy answers text after /compact as a new message; refuse before starting anything.
		return nil, fmt.Errorf("%w: Antigravity /compact takes no retention notes; send /compact on its own", ErrContextUnsupported)
	}
	if remote {
		// SSH chats keep Pi and its JSONL LOCAL in a private CWD. Compaction is a
		// local summarization only: no SSH tools, connection or Run authority.
		root = workDir
	} else if core.IsDirectorylessProject(p) {
		if temporaryRoot, err = os.MkdirTemp("", "botsteam-compact-"); err != nil {
			return nil, err
		}
		root = temporaryRoot
	} else {
		root, err = filepath.Abs(root)
		if err == nil {
			root, err = filepath.EvalSymlinks(root)
		}
		if err != nil {
			return nil, err
		}
	}
	if (e.opts.PrepareRun != nil || managed != nil) && !remote {
		runtimeProject := *p
		runtimeProject.RootPath = root
		// Host-only setup/cleanup, NOT a Run: no persisted execution, prompt,
		// activeRuns registration or runtime-tool authority is created.
		if managed != nil {
			setup, err = e.opts.PrepareManagedRun(compactCtx, t, &runtimeProject, emp, "", *managed)
		} else {
			setup, err = e.opts.PrepareRun(compactCtx, t, &runtimeProject, emp, "")
		}
		if err != nil {
			return nil, fmt.Errorf("prepare compaction: %w", err)
		}
	}
	if core.IsDirectorylessProject(p) || remote {
		setup.MCPSnapshot = nil
	}
	leading := emp.Role == "leader" && t.Mode == core.ModeLeader && core.AllowsToolCapability(emp.ToolCapabilities, "planning")
	system := systemPrompt(emp, leading)
	env := map[string]string{}
	for k, v := range setup.Env {
		env[k] = v
	}
	env["BOTSTEAM_CACHE_KEY"] = runCacheKey(emp, system, t, remote)
	env["BOTSTEAM_SESSION_AFFINITY"] = plan.id
	caps, err := json.Marshal(emp.ToolCapabilities)
	if err != nil {
		return nil, err
	}
	env["BOTSTEAM_TOOL_CAPABILITIES"] = string(caps)
	if leading {
		env["BOTSTEAM_TOOLSET"] = "leader"
	}
	if core.LoopToolsAvailable(t, p) {
		env["BOTSTEAM_LOOP_TOOLS"] = "1" // same tool loadout as this Bot's normal runs
	}
	applyFastModeEnv(env, e.opts.AgentDir, emp)
	autoCompact := false // this client exclusively performs ONE native compact
	config := piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: system, ExtensionPath: setup.ExtensionPath, Env: env, MCPSnapshot: setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, AutoCompaction: &autoCompact, SessionDir: plan.dir, SessionID: plan.id, SessionFile: plan.file}
	// Same tool loadout as normal runs (codemode included when enabled).
	config.Codemode = true
	config.CommandTimeout = compactionRPCTimeout // summaries may take longer than an ordinary control RPC
	if err = verifyRunSession(emp, &config); err != nil {
		return nil, err
	}
	if acpChat {
		// agy's own /compact on this chat's existing native session; never a new one.
		e.applyACP(&config, emp, false)
		config.ACPResumeOnly = true
	}
	checkPrivacy := func() error {
		return e.checkCompactionPrivacy(compactCtx, t.ProjectID, plan.marker.PrivateEpoch)
	}
	client, err = piruntime.NewClient(config)
	if err != nil {
		return nil, err
	}
	if err = checkPrivacy(); err != nil {
		return nil, err
	}
	if err = client.Start(compactCtx); err != nil {
		if errors.Is(err, piruntime.ErrNothingToCompact) {
			return nil, fmt.Errorf("%w: %w", ErrContextUnavailable, err)
		}
		return nil, err
	}
	if _, err = client.ConfirmStartup(compactCtx); err != nil {
		return nil, err
	}
	state, err := client.GetState(compactCtx)
	if err != nil {
		return nil, err
	}
	if acpChat {
		if !state.ACPResumed {
			return nil, fmt.Errorf("%w: Antigravity did not reopen this chat", ErrContextUnavailable)
		}
	} else if state.SessionID != plan.id {
		return nil, fmt.Errorf("%w: Pi resumed a different session", ErrContextUnavailable)
	}
	var before *int
	if acpChat && (state.SessionID == "" || plan.marker.ACPCompactedSession != state.SessionID) {
		if stats, err := client.GetSessionStats(compactCtx); err == nil && stats != nil && stats.SessionID == state.SessionID && stats.ContextUsage != nil {
			before = stats.ContextUsage.Tokens
		}
	}
	a := newCompactionAttempt(taskID, "", trigger, emp)
	a.beforeSend = checkPrivacy
	res, err, persistErr := e.runCompactionRPC(compactCtx, client, a, instructions, instructions, before)
	if errors.Is(err, piruntime.ErrNothingToCompact) {
		err = fmt.Errorf("%w: %w", ErrContextUnavailable, err)
	}
	if err != nil || persistErr != nil {
		return nil, errors.Join(err, persistErr)
	}
	// Native completion is already durable. Update the meter and memory marker
	// on a cleanup context, without changing the completed turn's accounting.
	audit, stop := e.cleanupContext()
	defer stop()
	var payload []byte
	var statsErr error
	if acpChat {
		// agy's local gen_metadata only records updated context occupancy on the
		// next model generation; invalidate the pre-compact reading immediately
		// while preserving the known window size (empty run_id excludes TurnUsage).
		cleared := &piruntime.SessionStats{SessionID: plan.id, ContextUsage: &piruntime.ContextUsage{}}
		if cur, err := client.GetSessionStats(audit); err == nil && cur != nil {
			if cur.ContextUsage != nil {
				cleared.ContextUsage.ContextWindow = cur.ContextUsage.ContextWindow
			}
			// Remember the gen_metadata total token watermark at manual compact so
			// the next turn's auto-compact does not re-compact stale pre-compact rows.
			if state.SessionID != "" {
				plan.marker.ACPCompactedSession = state.SessionID
				plan.marker.ACPCompactedTotal = cur.Tokens.Total
			}
		}
		payload, _ = json.Marshal(cleared)
		result = errors.Join(result, e.emit(audit, taskID, "", "context_usage", string(payload)))
	} else {
		var stats *piruntime.SessionStats
		stats, statsErr = client.GetSessionStats(audit)
		if statsErr == nil && stats != nil {
			stats.SessionID = plan.id
			payload, _ = json.Marshal(stats)
			result = errors.Join(result, e.emit(audit, taskID, "", "context_usage", string(payload)))
		}
	}
	if plan.marker.Memory == nil {
		plan.marker.Memory = &memoryCheckpoint{Overflow: true}
	} else {
		cp := cloneMemoryCheckpoint(*plan.marker.Memory)
		plan.marker.Memory = &cp
	}
	plan.marker.Memory.Refresh = true
	result = errors.Join(result, statsErr, plan.writeMarker(plan.marker))
	return res, result
}

// Caller owns mu: admission checks and installation of the maintenance fence are
// atomic with ALL job registrations, including queued turns and terminal cleanup.
func (e *Engine) idleContextLocked(ctx context.Context, id string) (*core.Task, *core.Project, *core.Employee, sessionPlan, string, error) {
	fail := func(err error) (*core.Task, *core.Project, *core.Employee, sessionPlan, string, error) {
		return nil, nil, nil, sessionPlan{}, "", err
	}
	if e.closed {
		return fail(ErrClosed)
	}
	if e.initErr != nil {
		return fail(e.initErr)
	}
	t, err := e.store.GetTask(ctx, id)
	if err != nil {
		return fail(err)
	}
	if t == nil {
		return fail(ErrContextUnavailable)
	}
	if e.chatCompactingLocked(t) || e.activeRuns[id] != nil {
		return fail(ErrContextBusy)
	}
	if e.fencedLocked(t.ProjectID, t.ConversationID) {
		return fail(ErrContextBusy)
	}
	tasks, err := e.store.ListTasksByProject(ctx, t.ProjectID)
	if err != nil {
		return fail(err)
	}
	stale := false
	for i := range tasks {
		other := &tasks[i]
		if !sameContextChat(t, other) {
			continue
		}
		if !store.Terminal(other.Status) || e.jobs[other.ID] != nil || e.activeRuns[other.ID] != nil {
			return fail(ErrContextBusy)
		}
		if other.ParentID == "" && other.Kind == "" && other.AssignedEmployeeID == t.AssignedEmployeeID && (other.CreatedAt.After(t.CreatedAt) || (other.CreatedAt.Equal(t.CreatedAt) && other.ID > t.ID)) {
			stale = true
		}
	}
	if t.ParentID != "" || t.Kind != "" || (t.Channel != core.ChannelDirect && t.ConversationID == "") || stale {
		return fail(fmt.Errorf("%w: select the latest root chat turn", ErrContextUnavailable))
	}
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return fail(err)
	}
	if p == nil {
		return fail(ErrContextUnavailable)
	}
	remote := remoteProject(p)
	emp, err := e.store.GetEmployee(ctx, t.AssignedEmployeeID)
	if err != nil {
		return fail(err)
	}
	if emp == nil {
		return fail(ErrContextUnavailable)
	}
	emp, err = e.resolveConversationEmployeeModel(ctx, p, emp, t.ConversationID)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrContextUnavailable, err))
	}
	if err = e.checkCompactionWorkspace(ctx, p, t, emp); err != nil {
		return fail(err)
	}
	var plan sessionPlan
	namespace := ""
	if remote {
		plan = e.planLocalSSHSession(ctx, t, emp) // same local ssh- history the Runs use
		namespace = "ssh-"
	} else {
		plan = e.planSession(ctx, t, emp)
	}
	if !plan.taskScope && (plan.file == "" || plan.marker.TaskID != t.ID) {
		// Not yet migrated: the turn's history may still be in its legacy
		// model-scoped location. Compact it in place; the next turn copies it.
		legacy, found, findErr := e.findRootHistory(ctx, namespace, t, p, emp)
		if findErr != nil {
			return fail(findErr)
		}
		if found {
			plan = legacy
		}
	}
	if err := e.checkCompactionPrivacy(ctx, t.ProjectID, plan.marker.PrivateEpoch); err != nil {
		return fail(err)
	}
	if plan.taskScope || plan.file == "" || plan.marker.TaskID != t.ID {
		return fail(fmt.Errorf("%w: no current session for this Bot", ErrContextUnavailable))
	}
	file, err := os.Open(plan.file)
	if err != nil {
		return fail(ErrContextUnavailable)
	}
	reader := bufio.NewReaderSize(file, 64*1024)
	header, readErr := reader.ReadSlice('\n')
	var identity struct{ Type, ID, Cwd string }
	valid := readErr == nil && json.Unmarshal(header, &identity) == nil && identity.Type == "session" && identity.ID == plan.id
	_ = file.Close()
	if !valid {
		return fail(fmt.Errorf("%w: session identity mismatch", ErrContextUnavailable))
	}
	workDir := ""
	switch {
	case remote:
		if !privateSSHAgentCwd(identity.Cwd, p.ID) {
			return fail(fmt.Errorf("%w: session workspace changed", ErrContextUnavailable))
		}
		workDir = filepath.Clean(identity.Cwd)
	case !core.IsDirectorylessProject(p):
		if missing := core.LocalRootUnavailable(p); missing != nil {
			return fail(fmt.Errorf("%w: %v; restore the folder to compact this chat", ErrContextUnavailable, missing))
		}
		root, rootErr := filepath.EvalSymlinks(p.RootPath)
		// For Pi, verifyRunSession rebinds the verified private header before
		// launch. ACP does not use that path and keeps its strict CWD match.
		if rootErr != nil || !filepath.IsAbs(identity.Cwd) || emp.IsACPEmployee() && filepath.Clean(identity.Cwd) != filepath.Clean(root) {
			return fail(fmt.Errorf("%w: session workspace changed", ErrContextUnavailable))
		}
	}
	return t, p, emp, plan, workDir, nil
}

// privateSSHAgentCwd accepts only the host-created private local CWD of this
// SSH project (<data>/ssh-agent-cwd/<project>, private mode or DACL, not a link). It is never
// the remote root, and compaction never reaches the SSH host.
func privateSSHAgentCwd(cwd, projectID string) bool {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return false
	}
	clean := filepath.Clean(cwd)
	if filepath.Base(clean) != projectID || filepath.Base(filepath.Dir(clean)) != "ssh-agent-cwd" {
		return false
	}
	return remotessh.CheckPrivateDirectory(clean) == nil
}

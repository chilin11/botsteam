package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// yieldGrace bounds how long a yielding Leader may finish its current turn.
var yieldGrace = 15 * time.Second

func (e *Engine) execute(j *job) (result error) {
	// Load on a fresh context so even cancellation before the goroutine starts is durable.
	load, cancel := e.cleanupContext()
	t, err := e.store.GetTask(load, j.taskID)
	cancel()
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("task %s not found", j.taskID)
	}
	cause := store.PreRunUnknown
	defer func() { result = e.finishExecution(j, t, cause, result) }()
	for {
		if err = j.ctx.Err(); err != nil {
			return err
		}
		e.setPhase(j, "waiting_dependency")
		if err = e.waitDependencies(j.ctx, t); err != nil {
			return err
		}
		if err = e.waitDirectTurn(j.ctx, t, func() { e.setPhase(j, "conversation_queue") }); err != nil {
			return err
		}
		if t.Kind == core.TaskKindReview {
			if skipped, skipErr := e.skipIdleReview(j.ctx, t); skipErr != nil || skipped {
				return skipErr
			}
		}
		p, getErr := e.store.GetProject(j.ctx, t.ProjectID)
		if getErr != nil {
			cause = store.PreRunProjectRead
			return getErr
		}
		if p == nil {
			cause = store.PreRunProjectMissing
			return fmt.Errorf("project %s not found", t.ProjectID)
		}
		emp, getErr := e.store.GetEmployee(j.ctx, t.AssignedEmployeeID)
		if getErr != nil {
			cause = store.PreRunMemberRead
			return getErr
		}
		if emp == nil {
			cause = store.PreRunMemberMissing
			return fmt.Errorf("employee %s not found", t.AssignedEmployeeID)
		}
		// Keep the admitted model (including a frozen chat override) for this
		// same task's queued work and final reply. Other profile settings stay live.
		model, getErr := e.resolveTaskEmployeeModel(j.ctx, p, j.admitted, t)
		if getErr != nil {
			if errors.Is(getErr, ErrEmployeeDisabled) {
				cause = store.PreRunMemberDisabled
			} else if j.admitted != nil {
				cause = store.PreRunModelResolve
			}
			return getErr
		}
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel = model.ProviderID, model.ModelID, model.ThinkingLevel
		root := ""
		remote := remoteProject(p)
		if err = e.checkRemoteTaskTarget(j.ctx, t, p); err != nil {
			cause = store.PreRunWorkspaceTarget
			return err
		}
		if remote {
			// No local path, stat or symlink resolution: the frozen target lives
			// only on the verified SSH authority, never as a local fallback.
		} else if core.IsDirectorylessProject(p) {
			if t.Channel != core.ChannelDirect || t.Mode != core.ModeDirect || t.AssignedEmployeeID != p.DefaultEmployeeID || t.ParentID != "" {
				cause = store.PreRunWorkspacePrepare
				return errors.New("invalid directoryless direct task")
			}
			root, getErr = os.MkdirTemp("", "botsteam-direct-")
			if getErr != nil {
				cause = store.PreRunWorkspacePrepare
				return getErr
			}
			defer os.RemoveAll(root) // after Pi close, stream drain and run cleanup
		} else {
			root, getErr = filepath.Abs(p.RootPath)
			if getErr != nil {
				cause = store.PreRunWorkspacePrepare
				return getErr
			}
		}
		missing := ""
		if !remote {
			var cleanupRoot func()
			if root, missing, cleanupRoot, getErr = resolveLocalRunRoot(p, root); getErr != nil {
				cause = store.PreRunWorkspacePrepare
				return getErr
			}
			defer cleanupRoot() // after Pi close, stream drain and run cleanup
		}
		lane := root
		if core.IsDirectorylessProject(p) {
			lane = "direct:" + p.ID // track the chat, not random temporary paths
		}
		if missing != "" {
			lane = "missing:" + p.ID
		}
		j.missingRoot = missing
		if remote {
			// Retain authority identity for cleanup tracking, not normal exclusion.
			lane = "remote:" + p.Workspace.AuthorityID
		}
		release, getErr := e.acquireTaskLane(j, lane, "", func() { e.setPhase(j, "run_slot_queue") })
		if getErr != nil {
			return getErr
		}
		// A remote run may become unconfirmed while this task waits for a slot.
		if remote {
			if getErr = e.checkRemoteTaskTarget(j.ctx, t, p); getErr != nil {
				release()
				cause = store.PreRunWorkspaceTarget
				return getErr
			}
		}
		attemptErr := e.attempt(j, t, p, emp, root)
		if errors.Is(attemptErr, errRemoteQuarantined) {
			// The remote process may still run: retain its reservation until a
			// confirmed receipt or audited user acknowledgement.
			e.retainRemoteReservation(t.ID, release)
			return attemptErr
		}
		release() // process close and event drain have completed before root/slot release
		if !errors.Is(attemptErr, errYield) {
			return attemptErr
		}
		e.setPhase(j, "waiting_children")
		if err = e.waitChildren(j.ctx, t.ID); err != nil {
			return err
		}
	}
}
func (e *Engine) waitDependencies(ctx context.Context, t *core.Task) error {
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		ready := true
		for _, id := range t.DependencyTaskIDs {
			dep, err := e.store.GetTask(ctx, id)
			if err != nil {
				return err
			}
			if dep == nil || dep.ProjectID != t.ProjectID || dep.ParentID != t.ParentID {
				return errors.New("dependency owner mismatch or missing")
			}
			if store.Terminal(dep.Status) && dep.Status != core.TaskCompleted {
				if dep.Control != nil && (dep.Control.UserInterrupted || dep.Control.BlockedBy != "") {
					if err := e.store.BlockTask(ctx, t.ID, dep.ID); err != nil {
						return err
					}
					return fmt.Errorf("%w: %s", errDependencyInterrupted, dep.ID)
				}
				return fmt.Errorf("%w: dependency %q (%s) ended %s", errDependencyFailed, store.BoundText(dep.Title, 160), dep.ID, dep.Status)
			}
			if dep.Status != core.TaskCompleted {
				ready = false
			}
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
func (e *Engine) waitChildren(ctx context.Context, parentID string) error {
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		children, err := e.store.ListSubtasks(ctx, parentID)
		if err != nil {
			return err
		}
		ready := true
		for _, child := range children {
			if !store.Terminal(child.Status) {
				ready = false
				break
			}
		}
		if ready {
			// Terminal persistence can precede final job removal. Takeover must
			// wait for Pi teardown, event draining and all file leases to settle.
			e.mu.Lock()
			for _, child := range children {
				if e.jobs[child.ID] != nil {
					ready = false
					break
				}
			}
			e.mu.Unlock()
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
func (e *Engine) attempt(j *job, t *core.Task, p *core.Project, emp *core.Employee, root string) (result error) {
	e.mu.Lock()
	compacting := e.chatCompactingLocked(t)
	e.mu.Unlock()
	if compacting {
		return ErrContextBusy
	}
	attemptStarted := time.Now()
	if err := e.store.UpdateTaskStatus(j.ctx, t.ID, core.TaskRunning); err != nil {
		return err
	}
	runID := core.NewID("run")
	prompt, _, refs, err := e.assemble(WithMissingWorkspace(j.ctx, j.missingRoot), t, p, emp, root)
	if err != nil {
		return err
	}
	// Root chat work continues one persisted Pi session (PI-Desktop style): later
	// turns send only what is new, so earlier history stays a cached prefix.
	remote := remoteProject(p)
	var plan sessionPlan
	if remote {
		plan = e.planLocalSSHSession(j.ctx, t, emp)
	} else {
		plan = e.planSession(j.ctx, t, emp)
	}
	namespace := ""
	if remote {
		namespace = "ssh-"
	}
	plan, err = e.prepareMainHandover(j.ctx, t, p, emp, plan, namespace)
	if err != nil {
		return err
	}
	// A continued session's first model call tells whether the provider still
	// cached it after this idle gap; that sample sets future member continuation.
	// A changed model/system (root chats continue across both) changes the cache
	// key and misses regardless of the gap, so it is no evidence about the window.
	if plan.kind != sessionFresh && plan.marker.ConfigKey == promptCacheKey(emp, prompt.system) {
		if at, ok := plan.lastUsed(); ok {
			e.cacheWindows.expect(runID, cacheModelKey(emp), at)
			defer e.cacheWindows.forget(runID)
		}
	}
	retainSession := false // an unknown remote process may still append to its history
	if plan.release != nil {
		defer func() {
			if !retainSession {
				plan.release() // after Pi close/event drain/terminal persistence below
			}
		}()
	}
	// Registered before the teardown defer below: rebinds history after Pi closes.
	missing := &missingSession{root: j.missingRoot, cwd: j.missingRoot}
	defer missing.restore(&plan, t.ID)
	leaderTurn := emp.Role == "leader" && t.Mode == core.ModeLeader
	var team []teamMember
	reviewGate := ""
	if leaderTurn {
		if team, err = e.teamMembers(j.ctx); err != nil {
			return err
		}
		reviewGate = e.reviewGateID(j.ctx)
	}
	teamSHA, rulesSHA := contextHashes(prompt, team)
	if plan.kind == sessionDelegated && !leaderTurn {
		plan.kind = sessionNewTurn // only a Leader resumes after delegation
	}
	switch plan.kind {
	case sessionDelegated:
		if prompt.full, prompt.deliveryCursor, err = e.resumePromptSince(j.ctx, t, plan.marker.Deliveries); err != nil {
			return err
		}
	case sessionNewTurn:
		control, controlErr := e.store.TaskControl(j.ctx, t.ID)
		if controlErr != nil {
			return controlErr
		}
		prompt.full, prompt.deliveryCursor = newTurnPrompt(t, prompt, team, reviewGate, control, plan.marker), nil
	}
	loopSuffix, workflowRan, err := e.loopTurn(j.ctx, t)
	if err != nil {
		return err
	}
	prompt.full += loopSuffix
	if t.ParentID == "" {
		prompt.full, err = e.appendQueuedSteers(j.ctx, t.ID, runID, prompt.full)
		if err != nil {
			return err
		}
	}
	nextMarker := nextSessionMarker(t, plan, teamSHA, rulesSHA, promptCacheKey(emp, prompt.system), prompt.workflows != nil)
	nextMarker.WorkspaceMissing, nextMarker.SkillsSHA = prompt.workspaceMissing != "", prompt.skills.sha
	if plan.kind == sessionDelegated { // a resume prompt carries no workspace status or skills catalog
		nextMarker.WorkspaceMissing, nextMarker.SkillsSHA = plan.marker.WorkspaceMissing, plan.marker.SkillsSHA
	}
	e.beginMemoryContext(j, plan)
	run := &core.Run{ID: runID, TaskID: t.ID, EmployeeID: emp.ID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, Status: core.RunStarting, InputPrompt: runInput(t, prompt, refs, plan)}
	e.mu.Lock()
	if j.ctx.Err() != nil {
		e.mu.Unlock()
		return j.ctx.Err()
	}
	err = e.store.CreateRun(j.ctx, run)
	if err == nil {
		j.runID = runID
		j.phase = "starting"
		j.questionsClosed = false
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	defer e.cancelRunQuestions(t.ID, runID)
	var client *piruntime.Client
	var setup RunSetup
	var finishEvents func() (string, error)
	var stopRefresh func()
	observed := newObservedChanges(root)
	finalText := ""
	yielded := false
	loopFailure := ""
	remoteReserved, remoteStarted := false, false
	prompted, usageSettled, promptAccepted := false, false, false
	if plan.kind == sessionNewTurn || plan.kind == sessionDelegated {
		e.usageUncertain.Store(runID, true) // cleared only after a confirmed baseline
	}
	// All terminal writes use a timeout created HERE, after the attempt has ended.
	defer func() {
		e.blockSteers(j)
		// Fence decisions before process teardown or terminal persistence begins.
		e.cancelRunQuestions(t.ID, runID)
		if stopRefresh != nil {
			stopRefresh()
		}
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		var cleanupErr error
		if client != nil {
			if result != nil || j.ctx.Err() != nil || yielded {
				abortErr := client.Abort(cleanup)
				if abortErr != nil && cleanup.Err() != nil {
					cleanupErr = errors.Join(cleanupErr, abortErr)
				}
				if prompted && abortErr == nil && !usageSettled {
					settleCtx, stop := context.WithTimeout(cleanup, 2*time.Second)
					usageSettled = client.WaitSettled(settleCtx) == nil
					stop()
				}
			}
			// Refresh has joined, so no process snapshot can overwrite this final one.
			statsCtx, stop := context.WithTimeout(cleanup, 2*time.Second)
			if stats, err := client.GetSessionStats(statsCtx); err == nil {
				e.emitRunUsage(cleanup, t.ID, runID, stats, usageSettled)
			}
			stop()
			cleanupErr = errors.Join(cleanupErr, client.Close())
		}
		remoteUnknown := false
		if remote && remoteReserved {
			proofCtx, stop := context.WithTimeout(cleanup, 5*time.Second)
			var proof json.RawMessage
			var proofErr error
			if client == nil || !remoteStarted {
				proof, _ = json.Marshal(map[string]any{"cleanup": "not_started", "run_id": runID})
			} else if setup.CleanupProof == nil {
				proofErr = piruntime.ErrCleanupUnknown
			} else {
				proof, proofErr = setup.CleanupProof(proofCtx)
			}
			stop()
			if proofErr == nil {
				proofErr = e.store.SetRemoteExecutionState(cleanup, runID, setup.remoteFence(), "cleaned", proof)
			}
			remoteUnknown = proofErr != nil
			if remoteUnknown {
				e.markRemoteUnknown(t.ID, p.Workspace.AuthorityID)
			}
		}
		wip := ""
		if finishEvents != nil {
			var streamErr error
			wip, streamErr = finishEvents()
			cleanupErr = errors.Join(cleanupErr, streamErr)
		}
		if prompted && !remoteUnknown {
			e.persistMemoryAttempt(cleanup, j, plan, &nextMarker, promptAccepted)
		}
		// Only a clean yielded Run can safely retry a steer that Pi never
		// emitted as a user message. Terminal/unknown outcomes remain unconfirmed.
		cleanupErr = errors.Join(cleanupErr, e.finishAttemptSteers(cleanup, t.ID, runID, yielded && j.ctx.Err() == nil && cleanupErr == nil && !remoteUnknown))
		// Acceptance is not consumption. Commit only after a settled turn and
		// confirmed process/event cleanup; cancellation never moves the cursor.
		if prompted && usageSettled && cleanupErr == nil && !remoteUnknown && j.ctx.Err() == nil && (result == nil || yielded) {
			nextMarker.Deliveries = prompt.deliveryCursor
			if markerErr := plan.writeMarker(nextMarker); markerErr != nil {
				_ = e.emit(cleanup, t.ID, runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
			}
		}
		if setup.Cleanup != nil {
			setup.Cleanup()
		}
		e.baselines.Delete(runID)
		e.usageUncertain.Delete(runID)
		if plan.taskScope && !(yielded && j.ctx.Err() == nil && cleanupErr == nil) {
			_ = os.RemoveAll(plan.dir) // terminal: nothing will resume a task-scoped session
		}
		e.mu.Lock()
		delete(e.activeRuns, t.ID)
		e.mu.Unlock()
		if remoteUnknown {
			retainSession = true
			var settled json.RawMessage // a finished turn keeps its real outcome for after cleanup
			if !yielded && result == nil && cleanupErr == nil && j.ctx.Err() == nil {
				settled = remoteSettledOutcome(t, emp.ID, finalText, loopFailure, observed)
			}
			result = errors.Join(result, e.persistRemoteUnknown(cleanup, t, runID, setup.remoteFence(), settled))
			return // no terminal task/run state: the authority stays quarantined
		}
		if yielded && j.ctx.Err() == nil && cleanupErr == nil {
			if err := e.store.FinishRun(cleanup, runID, core.RunAborted, 130, "leader yielded; subprocess closed before worker dispatch"); err != nil {
				result = err
				return
			}
			if err := e.store.UpdateTaskStatus(cleanup, t.ID, core.TaskPending); err != nil {
				result = err
				return
			}
			result = errYield
			return
		}
		rs := core.RunSettled
		status, summary, reason := settledTerminal(t, finalText, loopFailure)
		if result != nil || cleanupErr != nil {
			status, rs = core.TaskFailed, core.RunFailed
			reason = fmt.Sprint(errors.Join(result, cleanupErr))
			summary = offlineOr(result, reason, store.BoundText("Execution failed: "+reason, 8192))
		}
		if j.ctx.Err() != nil {
			status, rs = core.TaskCancelled, core.RunAborted
			reason = j.ctx.Err().Error()
			summary = store.BoundText("[WIP; unverified streaming preview]\n"+wip, 8192)
			if strings.TrimSpace(wip) == "" {
				summary = "[WIP] Cancelled; no streamed text was observed. Inspect workspace before retry."
			}
			result = nil
		}
		unresolved := "Test evidence is model-reported only; engine did not run or verify tests."
		h := outputHandoff(t.ID, emp.ID, summary)
		// The pump has been joined above, so observed paths are complete and race-free.
		h.ChangedFiles, h.TestEvidence = observed.files, observed.evidence()
		// Only a member's own settled reply carries a conclusion; engine-written
		// failure, cancellation and loop summaries never become a headline.
		if t.ParentID != "" && result == nil && cleanupErr == nil && j.ctx.Err() == nil && loopFailure == "" {
			h.Headline = replyHeadline(finalText)
		}
		if status != core.TaskCompleted {
			h.UnresolvedIssues = store.BoundText(unresolved+" "+reason, 2048)
		}
		var diagnosis *core.PiFailure
		var failure *piruntime.Failure
		if status == core.TaskFailed && errors.As(result, &failure) {
			diagnosis = &core.PiFailure{Source: failure.Source, Code: failure.Code, Kind: failure.Kind, Detail: failure.Detail, Status: failure.Status}
		}
		persistErr := e.store.FinalizeTaskWithReply(cleanup, t.ID, runID, status, rs, summary, reason, h, finalText, diagnosis)
		// The full final reply and bounded handoff commit with the terminal event.
		result = errors.Join(result, cleanupErr, persistErr)
	}()
	if e.opts.PrepareRun != nil {
		// Hosts register permission/MCP roots through PrepareRun. Give them the
		// actual private CWD, never an empty path that resolves to the app source.
		runtimeProject := *p
		if core.IsDirectorylessProject(p) || missing.root != "" {
			runtimeProject.RootPath = root
		}
		setup, err = e.opts.PrepareRun(WithMissingWorkspace(j.ctx, missing.root), t, &runtimeProject, emp, runID)
		if core.IsDirectorylessProject(p) || missing.root != "" {
			setup.MCPSnapshot = nil // no project MCP configuration without a usable folder
		}
		if err != nil {
			return fmt.Errorf("prepare run: %w", err)
		}
	}
	thinking := emp.ThinkingLevel
	if thinking == "" {
		thinking = "off"
	}
	env := map[string]string{}
	for k, v := range setup.Env {
		env[k] = v
	}
	applyFastModeEnv(env, e.opts.AgentDir, emp)
	// Stable per-member cache key: runs share the cached tools+system prefix.
	env["BOTSTEAM_CACHE_KEY"] = promptCacheKey(emp, prompt.system)
	// Gateways route one conversation to one backend by this hyphenated header
	// (proxies often drop Pi's underscore session_id), keeping its cache warm.
	env["BOTSTEAM_SESSION_AFFINITY"] = runID
	if plan.dir != "" {
		env["BOTSTEAM_SESSION_AFFINITY"] = plan.id
	}
	caps, err := json.Marshal(emp.ToolCapabilities)
	if err != nil {
		return err
	}
	env["BOTSTEAM_TOOL_CAPABILITIES"] = string(caps)
	if emp.Role == "leader" && t.Mode == core.ModeLeader && t.ParentID == "" && core.AllowsToolCapability(emp.ToolCapabilities, "planning") {
		env["BOTSTEAM_TOOLSET"] = "leader" // only team Leaders may delegate (enforced in Go too)
	}
	if core.LoopToolsAvailable(t, p) {
		env["BOTSTEAM_LOOP_TOOLS"] = "1" // main Bot may schedule Loops (rechecked in Go)
	}
	sessionFile := ""
	if core.IsDirectorylessProject(p) || missing.root != "" {
		sessionFile = plan.file // Pi's --session-id lookup is scoped to CWD
		missing.remember(plan.file)
		if err = rebaseDirectorylessSession(sessionFile, root); err != nil {
			return err
		}
	}
	config := piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: prompt.system, ExtensionPath: setup.ExtensionPath, Env: env, MCPSnapshot: setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: thinking, AutoCompaction: &emp.AutoCompact, SessionDir: plan.dir, SessionID: plan.id, SessionFile: sessionFile}
	// Native Pi retries transient model failures within this Run; it never replays tools.
	config.TransientRetry = true
	// Pi's codemode is always on; each nested call keeps per-call hooks and role filters.
	config.Codemode = true
	if setup.WorkDir != "" {
		config.WorkDir = setup.WorkDir
		config.SessionFile = plan.file
	}
	if remote {
		if setup.ClientFactory == nil || setup.RemoteEpoch == "" {
			return errors.New("remote SSH transport unavailable for this Run; no local fallback")
		}
		session := RemoteSession{}
		if plan.dir != "" && plan.id != "" {
			session = RemoteSession{Key: filepath.Base(plan.dir), ID: plan.id, MustExist: plan.kind == sessionNewTurn || plan.kind == sessionDelegated}
		}
		if client, err = setup.ClientFactory(config, session); err != nil {
			return err
		}
		// Persist the fenced execution BEFORE any remote process can exist.
		if err = e.store.ReserveRemoteExecution(j.ctx, store.RemoteExecution{RunID: runID, TaskID: t.ID, ProjectID: p.ID, AuthorityID: p.Workspace.AuthorityID, Epoch: setup.RemoteEpoch, Workspace: *p.Workspace}); err != nil {
			client = nil
			return err
		}
		remoteReserved = true
	} else if client, err = piruntime.NewClient(config); err != nil {
		return err
	}
	if err = client.Start(j.ctx); err != nil {
		if remote && errors.Is(err, piruntime.ErrCleanupUnknown) {
			remoteStarted = true // the remote start outcome is uncertain: never assume not started
		}
		return fmt.Errorf("start pi: %w", err)
	}
	if remote {
		remoteStarted = true
		if err = e.store.SetRemoteExecutionState(j.ctx, runID, setup.RemoteEpoch, "running", nil); err != nil {
			return err
		}
	}
	e.mu.Lock()
	e.activeRuns[t.ID] = client
	e.mu.Unlock()
	startedAt := time.Now()
	if err = e.emit(j.ctx, t.ID, runID, "run_starting", emp.ID); err != nil {
		return err
	}
	effective, err := client.ConfirmStartup(j.ctx)
	if err != nil {
		return fmt.Errorf("model configuration: %w", err)
	}
	if effective == nil {
		return errors.New("model configuration returned no confirmed settings")
	}
	if err = e.store.UpdateRunEffectiveState(j.ctx, runID, effective.ModelID, effective.ThinkingLevel); err != nil {
		return err
	}
	ready, _ := json.Marshal(map[string]int64{"setup_ms": startedAt.Sub(attemptStarted).Milliseconds(), "configuration_ms": time.Since(startedAt).Milliseconds(), "total_ms": time.Since(attemptStarted).Milliseconds()})
	if err = e.emit(j.ctx, t.ID, runID, "run_ready", string(ready)); err != nil {
		return err
	}
	e.setPhase(j, "running")
	if plan.kind == sessionNewTurn || plan.kind == sessionDelegated {
		// Threshold compaction only at the turn boundary, before any prompt is in
		// flight and before the usage baseline, never from the in-turn refresher.
		if e.compactBeforePrompt(j.ctx, client, t.ID, runID, emp) {
			e.markMemoryRefresh(t.ID, runID)
			e.cacheWindows.forget(runID) // rewritten history misses the cache whatever the gap
		}
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
	}
	e.enableSteers(j)
	baseline := "not_needed"
	if plan.kind == sessionNewTurn || plan.kind == sessionDelegated {
		baseline = "unknown"
		// Usage of this run excludes earlier turns already in the continued session.
		if base, statsErr := client.GetSessionStats(j.ctx); statsErr == nil && base != nil {
			e.baselines.Store(runID, base.Tokens)
			e.usageUncertain.Delete(runID)
			baseline = "known"
		}
	}
	var emitRound func(context.Context, int, int) error
	finishEvents, stopRefresh, emitRound = e.streamEvents(client, t.ID, runID, emp, observed)
	rounds := 1
	if t.Loop != nil && !workflowLoop(t) {
		rounds = t.Loop.MaxRounds
	}
	for round := 1; round <= rounds; round++ {
		if round > 1 {
			if _, err := e.dispatchEmployee(j.ctx, t.AssignedEmployeeID); err != nil {
				loopFailure = err.Error()
				break // retain this round's settled reply; do not send another prompt
			}
		}
		if t.Loop != nil {
			shown, limit := loopProgress(t, round, rounds, workflowRan)
			if err = emitRound(j.ctx, shown, limit); err != nil {
				return err
			}
		}
		// Never present a prior round as the final reply if this round is cancelled.
		if round > 1 {
			finalText = ""
		}
		turnPrompt := prompt.full
		if round > 1 {
			turnPrompt = "Continue the same goal and acceptance criteria. Use the previous round's actual findings; correct remaining failures, check again where possible, and finish with exactly one LOOP_STATUS: COMPLETE, LOOP_STATUS: CONTINUE, or LOOP_STATUS: BLOCKED line. Do not repeat already completed work unnecessarily."
		}
		packet, memoryErr := e.prepareMemoryBoundary(j.ctx, j, t, p, round == 1 && plan.kind != sessionDelegated)
		if memoryErr != nil {
			return memoryErr
		}
		checkpointMarker := plan.marker
		if promptAccepted {
			checkpointMarker = nextMarker
		}
		packet = e.stageMemoryPrompt(j.ctx, j, plan, checkpointMarker, packet)
		turnPrompt = packet.appendTo(turnPrompt)
		if round == 1 {
			prompt.full = turnPrompt
			run.InputPrompt = runInput(t, prompt, append(append([]core.InputReference(nil), refs...), packet.inputReferences()...), plan)
			if err = e.store.UpdateRunInput(j.ctx, runID, run.InputPrompt); err != nil {
				return err
			}
			e.emitSessionContext(j.ctx, t.ID, runID, plan, baseline, len(prompt.full))
		}
		if err = e.emitPromptInput(j.ctx, t.ID, runID, round, turnPrompt, packet.inputReferences()); err != nil {
			return err
		}
		prompted = true // a failed acknowledgement may still have started work
		usageSettled = false
		disposition, promptErr := e.promptWithAttachments(j.ctx, client, t.ID, turnPrompt, round == 1 && plan.kind != sessionDelegated)
		if promptErr != nil {
			e.markMemoryRefresh(t.ID, runID) // a lost ACK is not delivery evidence
			return promptErr
		}
		if disposition != "accepted" {
			e.markMemoryRefresh(t.ID, runID)
			return fmt.Errorf("unexpected prompt disposition %q", disposition)
		}
		promptAccepted = true
		memoryCheckpoint := e.acceptMemoryBoundary(j, packet)
		nextMarker.Memory = &memoryCheckpoint
		e.recordMemoryDelivery(t.ID, runID, packet.inputReferences())
		if round == 1 {
			if markerErr := plan.writeMarker(nextMarker); markerErr != nil {
				if err := e.emit(j.ctx, t.ID, runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`); err != nil {
					return fmt.Errorf("persist session checkpoint warning: %w", errors.Join(markerErr, err))
				}
			}
		}
		waitCtx, waitCancel := context.WithCancel(j.ctx)
		settled := make(chan error, 1)
		go func() { settled <- client.WaitSettled(waitCtx) }()
		select {
		case <-j.ctx.Done():
			waitCancel()
			<-settled
			return j.ctx.Err()
		case <-j.yield:
			yielded = true
			grace := time.NewTimer(yieldGrace)
			select {
			case settleErr := <-settled:
				usageSettled = settleErr == nil
			case <-grace.C:
				waitCancel()
				<-settled
			case <-j.ctx.Done():
				waitCancel()
				<-settled
				grace.Stop()
				return j.ctx.Err()
			}
			grace.Stop()
			waitCancel()
			return errYield
		case err = <-settled:
			waitCancel()
			if err != nil {
				return err
			}
			usageSettled = true
		}
		select {
		case <-j.yield:
			yielded = true
			return errYield
		default:
		}
		finalText, err = client.FinalResult(j.ctx)
		if err != nil {
			return fmt.Errorf("final result: %w", err)
		}
		if strings.TrimSpace(finalText) == "" {
			return errors.New("empty final result")
		}
		if t.Loop == nil {
			break
		}
		failure, done, outcomeErr := e.settledLoopOutcome(j.ctx, t, runID, finalText, round, rounds, workflowRan)
		if outcomeErr != nil {
			return outcomeErr
		}
		if done {
			loopFailure = failure // authoritative reply remains intact
			break
		}
	}
	return nil
}

var errDependencyFailed = errors.New("upstream dependency did not complete")

// skipIdleReview settles a review gate without starting a model when no upstream
// task produced observable changes. This saves a full reviewer run (zero tokens).
func (e *Engine) skipIdleReview(ctx context.Context, t *core.Task) (bool, error) {
	deps := make([]*core.Task, 0, len(t.DependencyTaskIDs))
	for _, id := range t.DependencyTaskIDs {
		dep, err := e.store.GetTask(ctx, id)
		if err != nil {
			return false, err
		}
		if dep == nil {
			return false, nil
		}
		deps = append(deps, dep)
	}
	if len(deps) == 0 || reviewHasWork(deps) {
		return false, nil
	}
	cleanup, cancel := e.cleanupContext()
	defer cancel()
	summary := reviewSkippedPrefix + " No upstream write/edit or shell activity was observed, so there was nothing to review; the reviewer model was not started."
	h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "Engine skipped the review gate: no observed upstream changes.", "", 1)
	return true, e.store.FinalizeTask(cleanup, t.ID, "", core.TaskCompleted, core.RunSettled, summary, "", h)
}

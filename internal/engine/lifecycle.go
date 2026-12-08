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
		if len(t.DependencyTaskIDs) > 0 {
			e.setPhase(j, "waiting_dependency")
		} else {
			e.resetPhase(j) // nothing to wait for: no waiting_dependency event row
		}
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
		model, getErr := e.attemptModel(j, p, t) // the admitted model, or once switched, this Bot's fallback model
		if getErr != nil {
			if errors.Is(getErr, ErrEmployeeDisabled) {
				cause = store.PreRunMemberDisabled
			} else if j.admitted != nil {
				cause = store.PreRunModelResolve
			}
			return getErr
		}
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.FastMode = model.ProviderID, model.ModelID, model.ThinkingLevel, attemptFastMode(j, emp)
		root := ""
		remote := remoteProject(p)
		if remote && emp.IsACPEmployee() && len(t.Attachments) != 0 {
			return core.ErrSSHACPAttachments
		}
		if emp.IsACPEmployee() { // role/capabilities can change while queued
			if err = e.acpRunAllowed(j.ctx, t, emp, remote); err != nil {
				return err
			}
		}
		if err = e.checkRemoteTaskTarget(j.ctx, t, p); err != nil {
			cause = store.PreRunWorkspaceTarget
			return err
		}
		if remote {
			// No local path, stat or symlink resolution: the frozen target lives
			// only on the verified SSH authority, never as a local fallback.
		} else if core.IsDirectorylessProject(p) {
			if t.ParentID != "" || !e.admitDirectoryless(j.ctx, p, t.Channel, t.Mode, t.AssignedEmployeeID, t.ConversationID) {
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
		release, getErr := e.acquireTaskLane(j, t, lane, func() { e.setPhase(j, "run_slot_queue") })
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
		if errors.Is(attemptErr, errModelFallback) || errors.Is(attemptErr, errACPRotation) {
			continue // the same task, once, on this same Bot's fallback model
		}
		if !errors.Is(attemptErr, errYield) {
			return attemptErr
		}
		e.setPhase(j, "waiting_children")
		if err = e.waitChildren(j.ctx, t.ID); err != nil {
			return err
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
	waitBeforeSnap, stopBeforeSnap := startTurnSnapshot(j.ctx, p, t, root, "before")
	defer stopBeforeSnap()
	runID := core.NewID("run")
	// Root chat work continues one persisted Pi session; later turns send only what is new.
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
	var err error
	if plan, err = e.prepareMainHandover(j.ctx, t, p, emp, plan, namespace); err != nil {
		return err
	}
	if err = e.validateForkPlan(j.ctx, t, emp, plan); err != nil {
		return err
	}
	if emp.IsACPEmployee() && plan.dir == "" && plan.id == "" {
		// Correlate this isolated run with the account it opened on. An empty
		// directory still prevents creating or resuming ACP history.
		plan.id = runID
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
	if plan.kind == sessionDelegated && !leaderTurn {
		plan.kind = sessionNewTurn // only a Leader resumes after delegation
	}
	nativeACP := emp.IsACPEmployee()
	coordinatingACP := acpCoordinatorTask(t, emp)
	prep, err := e.prepareAttemptPrompt(j.ctx, j.missingRoot, t, p, emp, root, plan, leaderTurn, coordinatingACP, remote)
	if err != nil {
		return err
	}
	prompt, refs, team, reviewGate := prep.prompt, prep.refs, prep.team, prep.reviewGate
	teamSHA, rulesSHA, lazyRebuild := prep.teamSHA, prep.rulesSHA, prep.lazyRebuild
	// A continued session's first call tests whether the provider cache stayed warm.
	if plan.kind != sessionFresh && plan.marker.ConfigKey == runCacheKey(emp, prompt.system, t, remote) {
		if at, ok := plan.lastUsed(); ok {
			e.cacheWindows.expect(runID, cacheModelKey(emp), at)
			defer e.cacheWindows.forget(runID)
		}
	}
	switch {
	case coordinatingACP && plan.kind == sessionDelegated:
		// Full reconstruction is deferred to lazyRebuild until agy proves it
		// could not reopen its matching native session. Preserve later user steers.
		prompt.full = ""
	case nativeACP: // full coordinator packet or the ordinary native member brief
		if coordinatingACP && len(prompt.deliveryCursor) != 0 {
			prompt.full += "\n\n" + resumeInstruction // missing engine checkpoint after yield
		}
		prompt.full += acpSkillsBrief(prompt.skills, plan, coordinatingACP)
	case plan.kind == sessionDelegated:
		if prompt.full, prompt.deliveryCursor, err = e.resumePromptSince(j.ctx, t, plan.marker.Deliveries); err != nil {
			return err
		}
	case plan.kind == sessionNewTurn:
		control, controlErr := e.store.TaskControl(j.ctx, t.ID)
		if controlErr != nil {
			return controlErr
		}
		prompt.full, prompt.deliveryCursor = newTurnPrompt(t, prompt, team, reviewGate, control, plan.marker), nil
	}
	prompt.full = acpRotationPrompt(j, e.fallbackTurnPrompt(j, t, plan, leaderTurn, prompt.full))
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
	nextMarker := nextSessionMarker(t, plan, teamSHA, rulesSHA, runCacheKey(emp, prompt.system, t, remote), prompt.workflows != nil)
	nextMarker.WorkspaceMissing, nextMarker.SkillsSHA = prompt.workspaceMissing != "", prompt.skills.sha
	if plan.kind == sessionDelegated { // a resume prompt carries no workspace status or skills catalog
		nextMarker.WorkspaceMissing, nextMarker.SkillsSHA = plan.marker.WorkspaceMissing, plan.marker.SkillsSHA
	}
	// Pi and ACP share one memory contract: the same startup recall, reference
	// pins, invalidation and recheck notices at each Go-controlled prompt.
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
		j.runProvider = emp.ProviderID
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
	observed := attemptObserved(j, root)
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
		// Process teardown above may use its whole budget (an ACP stop can wait
		// for agy's process group). Receipts and terminal persistence get a fresh
		// one so a settled reply is never lost to an expired teardown context.
		persist, cancelPersist := e.cleanupContext()
		defer cancelPersist()
		cleanup = persist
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
		rotation := e.acpRotationAfter(cleanup, j, t, emp, plan.dir, plan.id, result, cleanupErr == nil && !remoteUnknown && !yielded)
		var fallback *modelFallback
		if rotation == nil {
			fallback = e.fallbackAfter(cleanup, j, t, p, emp, runID, result, cleanupErr == nil && !remoteUnknown && !yielded)
		}
		if plan.taskScope && fallback == nil && rotation == nil && !(yielded && j.ctx.Err() == nil && cleanupErr == nil) {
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
		if rotation != nil {
			result = e.beginACPRotation(cleanup, j, t, runID, rotation, result, observed)
			return
		}
		if fallback != nil {
			result = e.beginModelFallback(cleanup, j, t, runID, fallback, result, observed)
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
		unresolved := "Run did not deliver verified acceptance; inspect command receipts and recheck the workspace."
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
			diagnosis = &core.PiFailure{Source: failure.Source, Code: failure.Code, Kind: failure.Kind, Detail: failure.Detail, Status: failure.Status, ResetSeconds: failure.ResetSeconds}
		}
		persistErr := e.store.FinalizeTaskWithReply(cleanup, t.ID, runID, status, rs, summary, reason, h, finalText, diagnosis)
		persistErr = errors.Join(persistErr, e.finishCommandOrigin(cleanup, runID, j.ctx.Err() != nil || status == core.TaskCancelled, prompted && usageSettled && cleanupErr == nil && !remoteUnknown && rs == core.RunSettled && persistErr == nil))
		// The full final reply and bounded handoff commit with the terminal event.
		stopBeforeSnap()
		captureTurnSnapshot(p, t, root, "after")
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
	applyRunCacheEnv(env, t, emp, prompt.system, plan, remote, runID)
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
	if core.IsDirectorylessProject(p) || missing.root != "" {
		missing.remember(plan.file)
	}
	config := piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: prompt.system, ExtensionPath: setup.ExtensionPath, Env: env, MCPSnapshot: setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: thinking, AutoCompaction: &emp.AutoCompact, SessionDir: plan.dir, SessionID: plan.id, SessionFile: plan.file}
	config.OnStartupPhase = func(phase string) {
		raw, _ := json.Marshal(map[string]string{"phase": phase})
		_ = e.emit(j.ctx, t.ID, runID, "startup_phase", string(raw))
	}
	if nativeACP && !remote {
		config.ACPFileDiff, config.ACPAsk = setup.ACPFileDiff, e.acpAsker(t.ID, runID)
		config.ACPBrowserSocket = setup.ACPBrowserSocket
		config.ACPBrowserDisabled = setup.ACPBrowserDisabled || core.IsDirectorylessProject(p) || missing.root != ""
	}
	if coordinatingACP {
		if setup.ACPCoordinatorSocket == "" {
			return errors.New("Antigravity coordinator MCP binding missing")
		}
		config.ACPCoordinatorSocket = setup.ACPCoordinatorSocket
	} else if nativeACP {
		config.ACPDeliverySocket = setup.ACPDeliverySocket
	}
	// Native Pi retries transient model failures within this Run; it never replays tools.
	config.TransientRetry = true
	config.RotateWorkBuddy = true
	// Pi's codemode is always on; each nested call keeps per-call hooks and role filters.
	config.Codemode = true
	if setup.WorkDir != "" {
		config.WorkDir = setup.WorkDir
	}
	if err = verifyRunSession(emp, &config); err != nil {
		return err
	}
	e.applyACP(&config, emp, remote)
	if remote {
		if client, err = setup.remoteClient(config); err != nil {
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
		if err = e.markRemoteReady(j.ctx, runID, setup); err != nil {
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
	config.OnStartupPhase("confirming_model")
	effective, err := client.ConfirmStartup(j.ctx)
	if err != nil {
		return fmt.Errorf("model configuration: %w", err)
	}
	if effective == nil {
		return errors.New("model configuration returned no confirmed settings")
	}
	if nativeACP && !acpContextContinued(t, plan, effective) {
		// agy opened a new native context: nothing listed in the old memory
		// cursor reached it, so recall starts over as for a fresh session.
		e.resetMemoryContext(j)
	}
	if nativeACP && t.ParentID == "" {
		nextMarker.ACPSessionID = effective.SessionID
		if err = e.restoreACPRootWith(j.ctx, t, &plan, &prompt, effective, "", lazyRebuild); err != nil {
			return err
		}
		if lazyRebuild != nil && len(prompt.instructions) > 0 {
			_, rulesSHA = contextHashes(prompt, prompt.team)
		}
	}
	if err = e.store.UpdateRunEffectiveState(j.ctx, runID, effective.ModelID, effective.ThinkingLevel); err != nil {
		return err
	}
	ready, _ := json.Marshal(map[string]int64{"setup_ms": startedAt.Sub(attemptStarted).Milliseconds(), "configuration_ms": time.Since(startedAt).Milliseconds(), "total_ms": time.Since(attemptStarted).Milliseconds()})
	if err = e.emit(j.ctx, t.ID, runID, "run_ready", string(ready)); err != nil {
		return err
	}
	e.setPhase(j, "running")
	if thresholdCompactionBoundary(plan, t.ID, nativeACP, effective) {
		// Use the already-open session, before making it eligible for Steer or
		// taking the usage baseline. Never send task content as part of /compact.
		acpSessionID := ""
		if nativeACP {
			acpSessionID = effective.SessionID
		}
		compacting := false
		compacted, compactErr := e.compactBeforePrompt(j.ctx, client, t.ID, runID, emp, acpSessionID, plan.marker, func() { compacting = true; e.setPhase(j, "compacting") })
		if compactErr != nil {
			return compactErr
		}
		if compacted {
			e.markMemoryRefresh(t.ID, runID)
			e.cacheWindows.forget(runID) // rewritten history misses the cache whatever the gap
		}
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		if compacting {
			e.setPhase(j, "running")
		}
	}
	// Join the pre-turn Git snapshot before attachments or prompts can mutate the workspace.
	waitBeforeSnap()
	// Attachments become real project files (local or SSH) before the prompt
	// that refers to them; the same rule as promptWithAttachments' include.
	var attachmentErrors map[string]string
	includeAttachments := plan.kind != sessionDelegated && !(remote && emp.IsACPEmployee())
	if includeAttachments {
		attachmentErrors = e.saveTaskAttachments(j, t, p, root)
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
	releasePrefix, err := e.waitPrefixWarm(j.ctx, t, emp, prompt.system, rulesSHA, remote, runID)
	if err != nil {
		return err
	}
	defer releasePrefix()
	rounds := 1
	if t.Loop != nil && !workflowLoop(t) {
		rounds = t.Loop.MaxRounds
	}
	priorRounds := j.loopSubmitted // the first prompt of this Run still needs its full context
	for round := 1; round <= rounds-priorRounds; round++ {
		if round > 1 {
			if _, err := e.dispatchEmployee(j.ctx, t.AssignedEmployeeID); err != nil {
				loopFailure = err.Error()
				break // retain this round's settled reply; do not send another prompt
			}
		}
		if t.Loop != nil {
			shown, limit := loopProgress(t, priorRounds+round, rounds, workflowRan)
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
		var packet memoryBoundary
		packet, err = e.prepareMemoryBoundary(j.ctx, j, t, p, round == 1 && plan.kind != sessionDelegated)
		if err != nil {
			return err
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
		beforeWrite := func() error {
			if err := e.emitPromptInput(j.ctx, t.ID, runID, priorRounds+round, turnPrompt, packet.inputReferences()); err != nil {
				return err
			}
			if t.Loop != nil && !workflowLoop(t) && t.Loop.JobID == "" {
				j.loopSubmitted++ // a failed RPC write cannot prove non-delivery
			}
			prompted = true // once the RPC write starts, a failed ACK cannot prove non-delivery
			usageSettled = false
			return nil
		}
		disposition, promptErr := e.promptWithAttachments(j.ctx, client, t.ID, turnPrompt, round == 1 && includeAttachments, attachmentErrors, beforeWrite)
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
		failure, done, outcomeErr := e.settledLoopOutcome(j.ctx, t, runID, finalText, priorRounds+round, rounds, workflowRan)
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

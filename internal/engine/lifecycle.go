package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxRunThinkingBytes bounds persisted reasoning text per Run.
const maxRunThinkingBytes = 256 * 1024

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
	defer func() {
		if result == nil && j.ctx.Err() == nil {
			return
		}
		if errors.Is(result, errRemoteQuarantined) {
			return // unknown remote cleanup is NOT a terminal state; see AcknowledgeRemoteCleanup
		}
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		status, rs := core.TaskFailed, core.RunFailed
		summary := "Execution failed before a final result"
		reason := ""
		if result != nil {
			reason = result.Error()
			if errors.Is(result, errDependencyInterrupted) {
				summary = "Not executed: upstream was interrupted by the user"
			} else if errors.Is(result, errDependencyFailed) {
				summary = "Not executed: " + strings.TrimPrefix(reason, errDependencyFailed.Error()+": ")
			}
		}
		if j.ctx.Err() != nil {
			status, rs = core.TaskCancelled, core.RunAborted
			summary = "[WIP] Cancelled before execution or while queued; no verified final result"
			reason = j.ctx.Err().Error()
			if errors.Is(result, j.ctx.Err()) {
				result = nil
			}
		}
		h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "", "Inspect workspace; test results not verified", 1)
		result = errors.Join(result, e.store.FinalizeTask(cleanup, t.ID, "", status, rs, summary, reason, h))
	}()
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
			return getErr
		}
		if p == nil {
			return fmt.Errorf("project %s not found", t.ProjectID)
		}
		emp, getErr := e.store.GetEmployee(j.ctx, t.AssignedEmployeeID)
		if getErr != nil {
			return getErr
		}
		if emp == nil {
			return fmt.Errorf("employee %s not found", t.AssignedEmployeeID)
		}
		emp, getErr = e.ResolveEmployeeModel(j.ctx, p, emp)
		if getErr != nil {
			return getErr
		}
		root := ""
		remote := remoteProject(p)
		if err = e.checkRemoteTaskTarget(j.ctx, t, p); err != nil {
			return err
		}
		if remote {
			// No local path, stat or symlink resolution: the frozen target lives
			// only on the verified SSH authority, never as a local fallback.
		} else if core.IsDirectorylessProject(p) {
			if t.Channel != core.ChannelDirect || t.Mode != core.ModeDirect || t.AssignedEmployeeID != p.DefaultEmployeeID || t.ParentID != "" {
				return errors.New("invalid directoryless direct task")
			}
			root, getErr = os.MkdirTemp("", "botsteam-direct-")
			if getErr != nil {
				return getErr
			}
			defer os.RemoveAll(root) // after Pi close, stream drain and run cleanup
		} else {
			root, getErr = filepath.Abs(p.RootPath)
			if getErr != nil {
				return getErr
			}
		}
		if !remote {
			root, getErr = filepath.EvalSymlinks(root)
			if getErr != nil {
				return fmt.Errorf("workspace: %w", getErr)
			}
			info, getErr := os.Stat(root)
			if getErr != nil {
				return getErr
			}
			if !info.IsDir() {
				return errors.New("workspace is not a directory")
			}
		}
		e.setPhase(j, "workspace_queue")
		group := ""
		if t.ParentID != "" {
			group = "team:" + t.ParentID // siblings of one Leader turn run in parallel
		}
		lane := root
		if core.IsDirectorylessProject(p) {
			lane = "direct:" + p.ID // serialize one chat, not random temporary paths
		}
		if remote {
			// Opaque, conservative: remote roots cannot be compared locally.
			lane = "remote:" + p.Workspace.AuthorityID
		}
		release, getErr := e.acquireLane(j.ctx, lane, group, func() { e.setPhase(j, "run_slot_queue") })
		if getErr != nil {
			return getErr
		}
		attemptErr := e.attempt(j, t, p, emp, root)
		if errors.Is(attemptErr, errRemoteQuarantined) {
			// The remote process may still run: keep its lane and slot reserved
			// until a confirmed receipt or audited user acknowledgement.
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
	prompt, _, refs, err := e.assemble(j.ctx, t, p, emp, root)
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
	retainSession := false // an unknown remote process may still append to its history
	if plan.release != nil {
		defer func() {
			if !retainSession {
				plan.release() // after Pi close/event drain/terminal persistence below
			}
		}()
	}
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
	if t.Loop != nil {
		prompt.full += "\n\nLoop mode: work toward the user's goal, then check the acceptance criteria using available real evidence. Correct failures when possible. Do not claim unperformed checks. At the very end of each round output exactly one separate line: LOOP_STATUS: COMPLETE, LOOP_STATUS: CONTINUE, or LOOP_STATUS: BLOCKED. COMPLETE means you report the criteria met; BLOCKED means a genuine obstacle requiring the user. Explain evidence and remaining work before the status. Your assessment is not independent verification.\nAcceptance criteria:\n" + t.Loop.Criteria
	}
	nextMarker := sessionMarker{TaskID: t.ID, TeamSHA: teamSHA, RulesSHA: rulesSHA, ConfigKey: promptCacheKey(emp, prompt.system)}
	if plan.kind != sessionFresh && plan.marker.TaskID == t.ID {
		nextMarker.Deliveries = plan.marker.Deliveries
	}
	serviceTier, err := piruntime.ResolveServiceTier(e.opts.AgentDir, emp.ProviderID, emp.ModelID, emp.ServiceTier)
	if err != nil {
		return fmt.Errorf("service tier: %w", err)
	}
	systemHash, taskHash := sha256.Sum256([]byte(prompt.system)), sha256.Sum256([]byte(prompt.full))
	instructionRefs := append([]instructionSnapshot(nil), prompt.instructions...)
	for i := range instructionRefs {
		instructionRefs[i].Content = ""
	}
	input, _ := json.Marshal(struct {
		Version       int                           `json:"version"`
		TaskID        string                        `json:"task_id"`
		InputVersion  int                           `json:"input_version"`
		References    []core.InputReference         `json:"references"`
		ContextBytes  int                           `json:"context_bytes"`
		SystemSHA256  string                        `json:"system_sha256"`
		TaskSHA256    string                        `json:"task_sha256"`
		Instructions  []instructionSnapshot         `json:"instruction_snapshots"`
		ServiceTier   piruntime.ServiceTierSnapshot `json:"service_tier"`
		SessionMode   string                        `json:"session_mode"`
		SessionReason string                        `json:"session_reason"`
		WorkItemID    string                        `json:"work_item_id"`
		PromptBytes   int                           `json:"prompt_bytes"`
	}{2, t.ID, t.InputVersion, refs, len(prompt.context), fmt.Sprintf("%x", systemHash[:]), fmt.Sprintf("%x", taskHash[:]), instructionRefs, serviceTier, plan.mode(), plan.reason, plan.workItemID, len(prompt.full)})
	run := &core.Run{ID: runID, TaskID: t.ID, EmployeeID: emp.ID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, Status: core.RunStarting, InputPrompt: string(input)}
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
	endServiceTier, err := e.beginServiceTierRun(j.ctx, t.ID, runID, serviceTier)
	if err != nil {
		return err
	}
	defer endServiceTier()
	var client *piruntime.Client
	var setup RunSetup
	var finishEvents func() (string, error)
	var stopRefresh func()
	observed := newObservedChanges(root)
	finalText := ""
	yielded := false
	loopFailure := ""
	remoteReserved, remoteStarted := false, false
	prompted, usageSettled := false, false
	if plan.kind == sessionNewTurn || plan.kind == sessionDelegated {
		e.usageUncertain.Store(runID, true) // cleared only after a confirmed baseline
	}
	// All terminal writes use a timeout created HERE, after the attempt has ended.
	defer func() {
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
				proofErr = e.store.SetRemoteExecutionState(cleanup, runID, setup.RemoteEpoch, "cleaned", proof)
			}
			remoteUnknown = proofErr != nil
		}
		wip := ""
		if finishEvents != nil {
			var streamErr error
			wip, streamErr = finishEvents()
			cleanupErr = errors.Join(cleanupErr, streamErr)
		}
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
			result = errors.Join(result, e.persistRemoteUnknown(cleanup, t, runID, setup.RemoteEpoch))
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
		status, rs := core.TaskCompleted, core.RunSettled
		reason := ""
		summary := store.BoundText(strings.TrimSpace(finalText), 8192)
		if t.Loop != nil && loopFailure == "" {
			summary = store.BoundText("Loop completion is model-reported, not independently verified.\n"+summary, 8192)
		}
		if needsCapabilityEscalation(t, summary) {
			status = core.TaskFailed // model turn settled, but its work is not a successful dependency
			reason = "Capability escalation requested; see the persisted delivery"
		}
		if loopFailure != "" {
			status = core.TaskFailed
			reason = loopFailure
			summary = store.BoundText(loopFailure+"\n"+strings.TrimSpace(finalText), 8192)
		}
		if result != nil || cleanupErr != nil {
			status, rs = core.TaskFailed, core.RunFailed
			reason = fmt.Sprint(errors.Join(result, cleanupErr))
			summary = store.BoundText("Execution failed: "+reason, 8192)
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
		if status != core.TaskCompleted {
			h.UnresolvedIssues = store.BoundText(unresolved+" "+reason, 2048)
		}
		persistErr := e.store.FinalizeTaskWithReply(cleanup, t.ID, runID, status, rs, summary, reason, h, finalText)
		// The full final reply and bounded handoff commit with the terminal event.
		result = errors.Join(result, cleanupErr, persistErr)
	}()
	if e.opts.PrepareRun != nil {
		// Hosts register permission/MCP roots through PrepareRun. Give them the
		// actual private CWD, never an empty path that resolves to the app source.
		runtimeProject := *p
		if core.IsDirectorylessProject(p) {
			runtimeProject.RootPath = root
		}
		setup, err = e.opts.PrepareRun(j.ctx, t, &runtimeProject, emp, runID)
		if core.IsDirectorylessProject(p) {
			setup.MCPSnapshot = nil // no project MCP configuration in directoryless chats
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
	serviceTierEnv(env, serviceTier, emp.ProviderID, emp.ModelID)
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
	sessionFile := ""
	if core.IsDirectorylessProject(p) {
		sessionFile = plan.file // Pi's --session-id lookup is scoped to CWD
		if err = rebaseDirectorylessSession(sessionFile, root); err != nil {
			return err
		}
	}
	config := piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: prompt.system, ExtensionPath: setup.ExtensionPath, Env: env, MCPSnapshot: setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: thinking, AutoCompaction: &emp.AutoCompact, SessionDir: plan.dir, SessionID: plan.id, SessionFile: sessionFile}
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
	if t.ParentID != "" {
		// A failed member returns its scope to the Leader rather than making
		// repeated quota/model requests. Root chats retain their retry policy.
		if _, err = client.Call(j.ctx, "set_auto_retry", map[string]any{"enabled": false}); err != nil {
			return fmt.Errorf("disable member automatic retry: %w", err)
		}
	} else if err = client.ConfigureServiceTierRetry(j.ctx, serviceTier); err != nil {
		return fmt.Errorf("disable Fast automatic retry: %w", err)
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
	e.emitSessionContext(j.ctx, t.ID, runID, plan, baseline, len(prompt.full))
	var emitRound func(context.Context, int, int) error
	finishEvents, stopRefresh, emitRound = e.streamEvents(client, t.ID, runID, emp, observed)
	rounds := 1
	if t.Loop != nil {
		rounds = t.Loop.MaxRounds
	}
	for round := 1; round <= rounds; round++ {
		if t.Loop != nil {
			if err = emitRound(j.ctx, round, rounds); err != nil {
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
		prompted = true // a failed acknowledgement may still have started work
		usageSettled = false
		disposition, promptErr := client.Prompt(j.ctx, turnPrompt)
		if promptErr != nil {
			return promptErr
		}
		if disposition != "accepted" {
			return fmt.Errorf("unexpected prompt disposition %q", disposition)
		}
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
		status := loopStatus(finalText)
		if status == "COMPLETE" {
			// Completion is a model report, never independent verification.
			break
		}
		if status == "BLOCKED" {
			loopFailure = "Loop blocked; completion not verified."
			// Preserve the authoritative Pi reply; the terminal summary carries the outcome.
			break
		}
		if round == rounds {
			loopFailure = "Loop reached its round limit; completion not verified."
			// Preserve the authoritative Pi reply; the terminal summary carries the outcome.
		}
	}
	return nil
}

// The pump owns WIP text. Its closure joins the goroutine before reading it; deltas
// never feed finalText. The run subscription is reliable so persisted tool events and
// observed changed_files are complete; SQLite events are the replayable history.
// yieldGrace bounds how long a yielding Leader may finish its current turn.
var yieldGrace = 15 * time.Second

func (e *Engine) streamEvents(client *piruntime.Client, taskID, runID string, emp *core.Employee, observed *observedChanges) (func() (string, error), func(), func(context.Context, int, int) error) {
	ch := make(chan piruntime.EventRecord, 256)
	client.SubscribeEventsReliable(ch)
	done := make(chan struct{})
	roundAck := make(chan error, 1)
	statsCtx, stopStats := context.WithCancel(context.Background())
	statsRequests := make(chan struct{}, 1)
	statsDone := make(chan struct{})
	stopRefresh := func() { stopStats(); <-statsDone }
	go func() {
		defer close(statsDone)
		for {
			select {
			case <-statsCtx.Done():
				return
			case <-statsRequests:
			}
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-statsCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			// One worker owns all refresh/compaction RPCs. Burst requests collapse.
			select {
			case <-statsRequests:
			default:
			}
			ctx, cancel := context.WithTimeout(statsCtx, 4*time.Second)
			e.refreshRunStats(ctx, client, taskID, runID, emp)
			cancel()
		}
	}()
	var wip, pending, thinking strings.Builder
	thought := 0 // bounded per Run; reasoning is shown in the member trace only
	var streamErr error
	go func() {
		defer close(done)
		ticker := time.NewTicker(32 * time.Millisecond)
		defer ticker.Stop()
		first := true
		var messageIndex int
		messageOpen := false
		emit := func(kind, payload string) {
			ctx, cancel := e.cleanupContext()
			streamErr = errors.Join(streamErr, e.emit(ctx, taskID, runID, kind, payload))
			cancel()
		}
		flushThinking := func() {
			if thinking.Len() > 0 {
				emit("thinking_delta", thinking.String())
				thinking.Reset()
			}
		}
		flush := func() {
			flushThinking()
			if pending.Len() > 0 {
				emit("text_delta", pending.String())
				pending.Reset()
			}
		}
		defer flush()
		for {
			select {
			case <-ticker.C:
				flush()
			case rec, ok := <-ch:
				if !ok {
					return
				}
				if rec.Type == "botsteam_internal_loop_round" {
					flush()
					emit("loop_round", string(rec.Data))
					roundAck <- streamErr
					continue
				}
				if rec.Type == "message_update" {
					// Partial-message updates repeat the whole message; decode only
					// visible text and reasoning deltas.
					if !bytes.Contains(rec.Raw, []byte(`"text_delta"`)) && !bytes.Contains(rec.Raw, []byte(`"thinking_delta"`)) {
						continue
					}
					var update struct {
						AssistantMessageEvent struct {
							Type  string `json:"type"`
							Delta string `json:"delta"`
						} `json:"assistantMessageEvent"`
					}
					if json.Unmarshal(rec.Raw, &update) != nil {
						continue
					}
					if update.AssistantMessageEvent.Type == "thinking_delta" {
						// Never part of WIP, handoff or the final reply.
						if delta := update.AssistantMessageEvent.Delta; thought < maxRunThinkingBytes && delta != "" {
							if pending.Len() > 0 {
								flush() // keep text/thinking order in durable replay
							}
							delta = store.BoundText(delta, maxRunThinkingBytes-thought)
							thought += len(delta)
							thinking.WriteString(delta)
							if first || thinking.Len() >= 4096 {
								flushThinking()
								first = false
							}
						}
					} else if update.AssistantMessageEvent.Type == "text_delta" {
						flushThinking()
						text := update.AssistantMessageEvent.Delta
						if wip.Len() < 7800 {
							wip.WriteString(store.BoundText(text, 7800-wip.Len()))
						}
						pending.WriteString(text)
						if first || pending.Len() >= 4096 {
							flush()
							first = false
						}
					}
				} else {
					flush() // Preserve text/tool/settle ordering in durable replay.
					if rec.Type == "message_start" || rec.Type == "message_end" {
						// Pi repeats full content on message_end. Persist only a local
						// Run-scoped ordinal, never raw messages, prompts or duplicate text.
						var boundary struct {
							Message struct {
								Role string `json:"role"`
							} `json:"message"`
						}
						if json.Unmarshal(rec.Raw, &boundary) == nil && boundary.Message.Role == "assistant" {
							if rec.Type == "message_start" || !messageOpen {
								messageIndex++
								messageOpen = true
							}
							emit("assistant_"+rec.Type, fmt.Sprintf(`{"index":%d}`, messageIndex))
							if rec.Type == "message_end" {
								messageOpen = false
							}
						}
					}
					if rec.Type == "tool_execution_start" || rec.Type == "tool_execution_end" {
						observed.record(rec.Type, rec.Raw)
						emit(rec.Type, toolEventPayload(rec.Raw))
						if rec.Type == "tool_execution_end" {
							select {
							case statsRequests <- struct{}{}:
							default:
							}
						}
					}
				}
			}
		}
	}()
	return func() (string, error) {
			stopStats()
			client.UnsubscribeEvents(ch)
			close(ch)
			<-done
			stopRefresh()
			return wip.String(), streamErr
		}, stopRefresh, func(ctx context.Context, round, max int) error {
			payload, _ := json.Marshal(map[string]int{"round": round, "max_rounds": max})
			// Enqueue on the same reliable stream as Pi records so progress cannot
			// overtake the previous round's text or tool events during replay.
			select {
			case ch <- piruntime.EventRecord{Type: "botsteam_internal_loop_round", Data: payload}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-roundAck:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
}

func (e *Engine) refreshRunStats(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee) {
	stats, err := client.GetSessionStats(ctx)
	if err != nil || stats == nil {
		return
	}
	threshold := 75
	if emp != nil && emp.CompactThreshold > 0 {
		threshold = emp.CompactThreshold
	}
	if emp != nil && emp.AutoCompact && stats.ContextUsage != nil && stats.ContextUsage.Percent != nil && *stats.ContextUsage.Percent >= float64(threshold) {
		if result, err := client.Compact(ctx, "Auto-compact context due to threshold limit"); err == nil && result != nil {
			if raw, err := json.Marshal(result); err == nil {
				_ = e.emit(ctx, taskID, runID, "context_compacted", string(raw))
			}
			if fresh, err := client.GetSessionStats(ctx); err == nil && fresh != nil {
				stats = fresh
			}
		}
	}
	e.emitRunUsage(ctx, taskID, runID, stats, false)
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

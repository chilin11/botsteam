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
var errPiHistoryLost = errors.New("Pi coordinator history could not be confirmed before prompt")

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
	// Legacy gates may predate the persisted read_only flag.
	if t.Kind == core.TaskKindReview {
		t.ReadOnly = true
	}
	if j.planning > 0 {
		t.ReadOnly = true
	}
	coldPi := false
	cause := store.PreRunUnknown
	clock := newAttemptClock(j, j.approved)
	defer func() {
		cancelled := j.ctx.Err() != nil
		before := time.Now()
		result = e.finishExecution(j, t, cause, result)
		if clock != nil && cancelled && result == nil && clock.terminal.IsZero() {
			clock.settled(core.TaskCancelled, before, time.Now(), nil)
		}
		e.performance.record(clock, result, cancelled)
	}()
	if j.barrier != nil {
		select {
		case <-j.ctx.Done():
			return j.ctx.Err()
		case <-j.barrier.ready:
			if j.barrier.err != nil {
				return j.barrier.err
			}
		}
	}
	if j.approved {
		e.setPhase(j, "waiting_children")
		if err = e.waitChildren(j.ctx, t.ID); err != nil {
			return err
		}
	}
	for {
		if err = j.ctx.Err(); err != nil {
			return err
		}
		if len(t.DependencyTaskIDs) > 0 {
			e.setPhase(j, "waiting_dependency")
		} else {
			e.resetPhase(j) // nothing to wait for: no waiting_dependency event row
		}
		dependency := j.timings
		if dependency == nil {
			dependency = &phaseClock{}
		}
		prior := dependency.snapshot(time.Now()).Dependency
		err = e.waitTimedDependencies(j.ctx, t, dependency)
		clock.sample.Milliseconds["dependency_wait_ms"] = new(float64(dependency.snapshot(time.Now()).Dependency-prior) / float64(time.Millisecond))
		if err != nil {
			return err
		}
		var queued time.Time
		err = e.waitDirectTurn(j.ctx, t, func() {
			if queued.IsZero() {
				queued = time.Now()
			}
			e.setPhase(j, "conversation_queue")
		})
		queueEnd := time.Now()
		if queued.IsZero() && err == nil {
			queued = queueEnd
		}
		clock.span("conversation_wait_ms", queued, queueEnd)
		if err != nil {
			return err
		}
		target, resolveErr := e.ResolveTaskTarget(j.ctx, t.ID)
		if resolveErr != nil {
			return resolveErr
		}
		if target != nil {
			if !e.ManagedExecutionAvailable() {
				return store.ErrExecutionBroker
			}
			if err = e.ensureExecution(j.ctx, target); err != nil {
				return err
			}
			e.mu.Lock()
			j.executionID = target.Ref.BindingID
			j.target = target
			e.mu.Unlock()
		}
		if t.Kind == core.TaskKindReview {
			if skipped, skipErr := e.skipIdleReview(j.ctx, t); skipErr != nil || skipped {
				if skipped && skipErr == nil {
					clock.sample.Outcome = "skipped"
					clock.terminal = time.Now()
				}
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
		if target != nil {
			if remoteProject(p) {
				return store.ErrIsolationRemote
			}
			if emp.IsACPEmployee() || core.IsACPProvider(emp.FallbackProviderID) || j.admitted.IsACPEmployee() || j.fallback != nil && j.fallback.employee.IsACPEmployee() {
				return store.ErrIsolationACP
			}
			selection, err := e.store.TaskModelSelection(j.ctx, t.ID)
			if err != nil {
				return err
			}
			if selection != nil && core.IsACPProvider(selection.ProviderID) {
				return store.ErrIsolationACP
			}
			p.RootPath = target.Root
		}
		if err = checkReviewMember(t, emp); err != nil {
			return err
		}
		// Freeze the admitted model, not the member profile.
		model, getErr := e.attemptModel(j, p, t) // the admitted model, or once switched, this Bot's fallback model
		if getErr != nil {
			if errors.Is(getErr, ErrEmployeeDisabled) {
				cause = store.PreRunMemberDisabled
			} else if j.admitted != nil {
				cause = store.PreRunModelResolve
			}
			return getErr
		}
		e.selectPhaseClock(j, model)
		clock.runtime(model)
		if j.planning > 0 && model.IsACPEmployee() {
			return store.ErrPlanACP
		}
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.FastMode = model.ProviderID, model.ModelID, model.ThinkingLevel, model.FastMode
		if j.planning > 0 && core.IsACPProvider(emp.FallbackProviderID) {
			emp.FallbackProviderID = ""
			emp.FallbackModelID = ""
		}
		t.PlanFirst = j.approved && !emp.IsACPEmployee()
		root := ""
		remote := remoteProject(p)
		clock.sample.Location = "local"
		if remote {
			clock.sample.Location = "ssh"
		}
		if err = e.checkAttemptRuntime(j.ctx, t, emp, remote); err != nil {
			return err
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
		if !remote && target == nil {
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
		var slotWait time.Time
		release, getErr := e.acquireTaskLane(j, t, lane, func() {
			slotWait = time.Now()
			j.timings.begin("slot", "")
			e.setPhase(j, "run_slot_queue")
		})
		slotEnd := time.Now()
		if slotWait.IsZero() && getErr == nil {
			slotWait = slotEnd
		}
		clock.span("slot_wait_ms", slotWait, slotEnd)
		if getErr == nil {
			clock.slot = slotEnd
		}
		j.timings.end()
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
		if emp, err = e.refreshReviewMember(j.ctx, t, emp, remote); err != nil {
			release()
			return err
		}
		if target != nil {
			if emp.IsACPEmployee() || core.IsACPProvider(emp.FallbackProviderID) {
				release()
				return store.ErrIsolationACP
			}
			if err = e.ValidateTarget(j.ctx, *target); err != nil {
				release()
				return err
			}
		}
		attemptErr := e.attempt(j, t, p, emp, root, coldPi, clock)
		if errors.Is(attemptErr, errYield) || attemptErr == errPiHistoryLost || errors.Is(attemptErr, errModelFallback) || errors.Is(attemptErr, errACPRotation) {
			e.performance.record(clock, attemptErr, j.ctx.Err() != nil)
			clock = nil
		}
		if j.timings != nil && j.fallback != nil {
			e.selectPhaseClock(j, &j.fallback.employee)
		}
		coldPi = attemptErr == errPiHistoryLost // Never retry a joined teardown/persistence failure.
		if errors.Is(attemptErr, errRemoteQuarantined) {
			// The remote process may still run: retain its reservation until a
			// confirmed receipt or audited user acknowledgement.
			e.retainRemoteReservation(t.ID, release)
			return attemptErr
		}
		release() // process close and event drain have completed before root/slot release
		if coldPi || errors.Is(attemptErr, errModelFallback) || errors.Is(attemptErr, errACPRotation) {
			clock = newAttemptClock(j, true)
			continue // the same task, once, on this same Bot's fallback model
		}
		if j.planning > 0 && attemptErr == errYield {
			return nil
		}
		if !errors.Is(attemptErr, errYield) {
			return attemptErr
		}
		e.setPhase(j, "waiting_children")
		clock = newAttemptClock(j, true)
		if err = e.waitChildren(j.ctx, t.ID); err != nil {
			return err
		}
	}
}
func (e *Engine) attempt(j *job, t *core.Task, p *core.Project, emp *core.Employee, root string, coldPi bool, clock *attemptClock) (result error) {
	e.mu.Lock()
	compacting := e.chatCompactingLocked(t)
	firstAttempt := j.runID == ""
	e.mu.Unlock()
	if compacting {
		return ErrContextBusy
	}
	attemptStarted := time.Now()
	if err := e.store.UpdateTaskStatus(j.ctx, t.ID, core.TaskRunning); err != nil {
		return err
	}
	waitBeforeSnap, stopBeforeSnap := func() {}, func() {}
	if firstAttempt && j.planning == 0 && !j.approved {
		// Even a failed first capture must not be replaced by a post-delegation baseline.
		waitBeforeSnap, stopBeforeSnap = startTurnSnapshot(j.ctx, e.store, p, t, root, "before")
		defer stopBeforeSnap()
	}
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
	if leaderTurn && !nativeACP {
		if coldPi {
			plan.coldPiSession()
		} else if err = e.preparePiLeaderResume(j.ctx, &plan, t.ID, firstAttempt); err != nil {
			return err
		}
	}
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
		resume := e.resumePromptSince
		if t.PlanFirst {
			resume = e.structuredResume
		}
		if prompt.full, prompt.deliveryCursor, err = resume(j.ctx, t, plan.marker.Deliveries); err != nil {
			return err
		}
	case plan.kind == sessionNewTurn:
		control, controlErr := e.store.TaskControl(j.ctx, t.ID)
		if controlErr != nil {
			return controlErr
		}
		notice := ""
		if !remote && !nativeACP {
			notice, err = e.piWorkspaceChange(j.ctx, t, &plan, j.target, root)
			if err != nil {
				return err
			}
		}
		prompt.full, prompt.deliveryCursor = newTurnPrompt(t, prompt, team, reviewGate, control, plan.marker)+notice, nil
	}
	prompt.full = acpRotationPrompt(j, e.fallbackTurnPrompt(j, t, plan, leaderTurn, prompt.full))
	loopSuffix, workflowRan, err := e.loopTurn(j.ctx, t)
	if err != nil {
		return err
	}
	prompt.full += loopSuffix
	if j.planning > 0 {
		prompt.full += "\n\nPLAN FIRST: This is a read-only proposal, not execution. Inspect only with read/ls/find/grep, team_list and read-only history, skill or memory tools. Call delegate_tasks once to submit a complete DAG for user confirmation. Do not execute work, use workflow_run or delegate_task, or finish with plain text. Previous drafts have no authority.\n" + j.revisionInput
	}
	if j.approved {
		prompt.full += "\nThe user approved the initial plan. The listed tasks were dispatched. Resume normal coordination from their actual deliveries; do not repeat the proposal."
	}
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
	err = e.createBoundRun(j.ctx, run, j.target)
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
	e.runFences.Store(runID, &runEventFence{clock: clock})
	defer e.runFences.Delete(runID)
	defer e.cancelRunQuestions(t.ID, runID)
	var client *piruntime.Client
	var setup RunSetup
	var finishEvents func() (string, error)
	var stopRefresh, stopNudges func()
	var detector *StuckDetector
	var stuck <-chan struct{}
	observed := attemptObserved(j, root)
	observed.unsupported = observed.unsupported || nativeACP || remote || missing.root != "" || core.IsDirectorylessProject(p)
	finalText := ""
	yielded := false
	var acceptedPi piAcceptedInput
	var confirmedPi bool
	loopFailure := ""
	remoteReserved, remoteStarted := false, false
	prompted, usageSettled, promptAccepted := false, false, false
	if plan.kind == sessionNewTurn || plan.kind == sessionDelegated {
		e.usageUncertain.Store(runID, true) // cleared only after a confirmed baseline
	}
	// All terminal writes use a timeout created HERE, after the attempt has ended.
	defer func() {
		teardown := time.Now()
		if e.opts.OnRunCleanup != nil {
			e.opts.OnRunCleanup(runID)
		}
		if stopNudges != nil {
			stopNudges()
		}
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
			clock.span("process_stop_ms", teardown, time.Now())
			if result == nil && usageSettled && !yielded && j.ctx.Err() == nil {
				// An independently failed stream/process is not successful
				// merely because a settle message was parsed before teardown.
				result = client.FinalWireError()
			}
		}
		remoteUnknown := false
		if remote && remoteReserved {
			proofStart := time.Now()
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
			clock.span("remote_proof_ms", proofStart, time.Now())
			if remoteUnknown {
				e.markRemoteUnknown(t.ID, p.Workspace.AuthorityID)
			}
		}
		wip := ""
		if finishEvents != nil {
			var streamErr error
			drainStart := time.Now()
			wip, streamErr = finishEvents()
			clock.span("drain_ms", drainStart, time.Now())
			cleanupErr = errors.Join(cleanupErr, streamErr)
		}
		// Process teardown above may use its whole budget (an ACP stop can wait
		// for agy's process group). Receipts and terminal persistence get a fresh
		// one so a settled reply is never lost to an expired teardown context.
		persist, cancelPersist := e.cleanupContext()
		defer cancelPersist()
		cleanup = persist
		// The reliable stream can trail WaitSettled. Recheck once after drain,
		// before any success checkpoint, fallback or yielded-run transition.
		select {
		case <-stuck:
			result, yielded, finalText = errStuckDetected, false, ""
			if j.ctx.Err() == nil {
				cleanupErr = errors.Join(cleanupErr, e.emit(cleanup, t.ID, runID, "stuck_detected", detector.terminal.payload()))
			}
		default:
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
			if confirmedPi && promptAccepted {
				nextMarker.PiWitness = plan.witnessAccepted(t.ID, acceptedPi)
			}
			if markerErr := plan.writeMarker(nextMarker); markerErr != nil {
				e.markMemoryRefresh(t.ID, runID)
				if nextMarker.Memory != nil {
					nextMarker.Memory.Refresh = true
				}
				_ = e.emit(cleanup, t.ID, runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
			}
		}
		if setup.Cleanup != nil {
			setup.Cleanup()
		}
		if j.target != nil {
			cleanupErr = errors.Join(cleanupErr, e.finishBoundRun(cleanup, runID, *j.target, cleanupErr == nil))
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
		j.stuck = nil
		delete(e.activeRuns, t.ID)
		e.mu.Unlock()
		if remoteUnknown {
			clock.sample.Outcome = "quarantined"
			retainSession = true
			var settled json.RawMessage // a finished turn keeps its real outcome for after cleanup
			if !yielded && result == nil && cleanupErr == nil && j.ctx.Err() == nil {
				settled = remoteSettledOutcome(t, emp.ID, finalText, loopFailure, observed)
			}
			result = errors.Join(result, e.persistRemoteUnknown(cleanup, t, runID, setup.remoteFence(), settled))
			return // no terminal task/run state: the authority stays quarantined
		}
		if yielded && j.ctx.Err() == nil && cleanupErr == nil {
			why := "leader yielded; subprocess closed before worker dispatch"
			if errors.Is(result, errPiHistoryLost) {
				why = errPiHistoryLost.Error()
			}
			saving := time.Now()
			if err := e.store.FinishRun(cleanup, runID, core.RunAborted, 130, why); err != nil {
				result = err
				return
			}
			if err := e.store.UpdateTaskStatus(cleanup, t.ID, core.TaskPending); err != nil {
				result = err
				return
			}
			clock.span("persist_ms", saving, time.Now())
			if !errors.Is(result, errPiHistoryLost) {
				result = errYield
			}
			return
		}
		if rotation != nil {
			saving := time.Now()
			result = e.beginACPRotation(cleanup, j, t, runID, rotation, result, observed)
			if result == errACPRotation {
				clock.span("persist_ms", saving, time.Now())
			}
			return
		}
		if fallback != nil {
			saving := time.Now()
			result = e.beginModelFallback(cleanup, j, t, runID, fallback, result, observed)
			if result == errModelFallback {
				clock.span("persist_ms", saving, time.Now())
			}
			return
		}
		stopBeforeSnap()
		if !yielded && j.planning == 0 {
			// Publish the final tree before terminal readers can observe the outcome.
			captureTurnSnapshot(e.store, p, t, root, "after")
		}
		// Snapshot I/O has its own timeout and must not exhaust the settlement budget.
		terminal, cancelTerminal := e.cleanupContext()
		defer cancelTerminal()
		captured := ""
		contextErr := j.ctx.Err()
		if client != nil && promptAccepted && cleanupErr == nil && !yielded && contextErr == nil {
			captured = client.CapturedUnconfirmedReply()
		}
		saving := time.Now()
		status, rs, persistErr := e.persistAttemptOutcome(terminal, t, attemptOutcome{
			runID: runID, employeeID: emp.ID, finalText: finalText, loopFailure: loopFailure,
			wip: wip, captured: captured, observed: observed,
			err: result, cleanupErr: cleanupErr, contextErr: contextErr,
		})
		clock.settled(status, saving, time.Now(), persistErr)
		if contextErr != nil {
			result = nil
		}
		persistErr = errors.Join(persistErr, e.finishCommandOrigin(terminal, runID, j.ctx.Err() != nil || status == core.TaskCancelled, prompted && usageSettled && cleanupErr == nil && !remoteUnknown && rs == core.RunSettled && persistErr == nil))
		result = errors.Join(result, cleanupErr, persistErr)
	}()
	var proof *planningProof
	if e.opts.PrepareRun != nil || j.target != nil {
		// Hosts register permission/MCP roots through PrepareRun. Give them the
		// actual private CWD, never an empty path that resolves to the app source.
		runtimeProject := *p
		if core.IsDirectorylessProject(p) || missing.root != "" {
			runtimeProject.RootPath = root
		}
		prepareCtx := WithMissingWorkspace(j.ctx, missing.root)
		if j.planning > 0 {
			proof = newPlanningProof()
			marker := planningRun{root: t.ID, run: runID, revision: j.planning, proof: proof}
			if !remote {
				if missing.root != "" {
					return store.ErrPlanStale
				}
				marker.directory, err = planningDirectory(root)
				if err != nil {
					return err
				}
			}
			prepareCtx = context.WithValue(prepareCtx, planningKey{}, marker)
		}
		if t.ParentID != "" {
			prepareCtx = context.WithValue(prepareCtx, preparedScopeKey{}, preparedScope{t.ID, t.ParentID, prompt.ownedPaths})
		}
		if j.target != nil {
			target, resolveErr := e.ResolveRunTarget(prepareCtx, runID)
			if resolveErr != nil || target == nil || *target != *j.target {
				return store.ErrExecutionLease
			}
			prepareCtx = context.WithValue(prepareCtx, executionTargetKey{}, *target)
			setup, err = e.opts.PrepareManagedRun(prepareCtx, t, &runtimeProject, emp, runID, *target)
		} else {
			setup, err = e.opts.PrepareRun(prepareCtx, t, &runtimeProject, emp, runID)
		}
		if t.ReadOnly || core.IsDirectorylessProject(p) || missing.root != "" {
			setup.MCPSnapshot = nil
		}
		if err != nil {
			return fmt.Errorf("prepare run: %w", err)
		}
	}
	if j.planning > 0 && (setup.ExtensionPath == "" || setup.Env["BOTSTEAM_BRIDGE_URL"] == "" || setup.Env["BOTSTEAM_RUN_TOKEN"] == "") {
		return store.ErrPlanReadonly
	}
	if t.Kind == core.TaskKindReview && !nativeACP && (setup.ExtensionPath == "" || setup.Env["BOTSTEAM_BRIDGE_URL"] == "" || setup.Env["BOTSTEAM_RUN_TOKEN"] == "") {
		return errors.New("automatic review requires the read-only Pi control extension")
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
	config := piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: prompt.system, ExtensionPath: setup.ExtensionPath, Env: env, MCPSnapshot: setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, AutoCompaction: &emp.AutoCompact, SessionDir: plan.dir, SessionID: plan.id, SessionFile: plan.file}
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
	// Automatic reviews use only the fixed inspection catalog.
	config.Codemode = t.Kind != core.TaskKindReview && j.planning == 0
	if j.planning > 0 {
		env["BOTSTEAM_READ_ONLY"] = "1"
		env["BOTSTEAM_CODEMODE"] = "0"
		config.PlanningReady = proof.ready
		env["BOTSTEAM_PLAN_CHALLENGE"] = proof.challenge
		delete(env, "BOTSTEAM_LOOP_TOOLS")
	}
	if setup.WorkDir != "" {
		config.WorkDir = setup.WorkDir
	}
	if j.target != nil {
		if config.WorkDir != j.target.Root {
			return store.ErrExecutionChanged
		}
		if target, err := e.ResolveRunTarget(j.ctx, runID); err != nil || target == nil || *target != *j.target {
			return store.ErrExecutionLease
		}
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
	client.SetRunObserver(clock.observer())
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
	if leaderTurn && !nativeACP && plan.dir != "" {
		confirmedPi = effective.SessionID != "" && effective.SessionID == plan.id
		if plan.kind == sessionDelegated && (!confirmedPi || !plan.hasPiHistory()) {
			// No prompt has been sent. Drain this client, return claimed input to
			// the queue and rebuild on a fresh, independently confirmed session.
			yielded = true
			return errPiHistoryLost
		}
		if coldPi && !confirmedPi {
			return errors.New("fresh Pi session identity mismatch")
		}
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
	clock.ready = time.Now()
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
	includeAttachments := j.planning == 0 && plan.kind != sessionDelegated && !(remote && emp.IsACPEmployee())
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
	if !nativeACP && !emp.IsACPEmployee() {
		detector = newStuckDetector()
		stuck = detector.detected
		e.mu.Lock()
		j.stuck = detector
		e.mu.Unlock()
		stopNudges = e.startStuckWorker(j, runID, detector)
	}
	finishEvents, stopRefresh, emitRound = e.streamEvents(client, t, runID, emp, observed, detector)
	releasePrefix, err := e.waitPrefixWarm(j.ctx, t, emp, prompt.system, rulesSHA, remote, runID, j.timings)
	if err != nil {
		return err
	}
	defer releasePrefix()
	defer j.timings.end()
	rounds := 1
	if t.Loop != nil && !workflowLoop(t) {
		rounds = t.Loop.MaxRounds
	}
	priorRounds := j.loopSubmitted // the first prompt of this Run still needs its full context
	persistent := t.Persist && j.planning == 0
	if persistent {
		rounds, priorRounds = persistLimit, j.persist.settled
	}
	for round := 1; round <= rounds-priorRounds; round++ {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		if round > 1 {
			if _, err := e.dispatchEmployee(j.ctx, t.AssignedEmployeeID); err != nil {
				loopFailure = err.Error()
				break // retain this round's settled reply; do not send another prompt
			}
		}
		if persistent {
			if err = emitRound(j.ctx, priorRounds+round, rounds); err != nil {
				return err
			}
		} else if t.Loop != nil {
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
		if persistent {
			if round > 1 {
				turnPrompt = "Continue the same task from its last checkpoint. Recheck remaining requirements using the existing conversation and actual results."
				turnPrompt, err = e.appendQueuedSteers(j.ctx, t.ID, runID, turnPrompt)
				if err != nil {
					return err
				}
			}
			turnPrompt = j.persist.prompt(turnPrompt)
		} else if round > 1 {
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
		beforeWrite := func(wirePrompt string) error {
			if err := j.ctx.Err(); err != nil {
				return err
			}
			if confirmedPi && round == 1 {
				acceptedPi = plan.piInput(wirePrompt)
			}
			if err := e.emitPromptInput(j.ctx, t.ID, runID, priorRounds+round, turnPrompt, packet.inputReferences()); err != nil {
				return err
			}
			if t.Loop != nil && !workflowLoop(t) && t.Loop.JobID == "" {
				j.loopSubmitted++ // a failed RPC write cannot prove non-delivery
			}
			j.timings.begin("prompt", runID)
			prompted = true // once the RPC write starts, a failed ACK cannot prove non-delivery
			usageSettled = false
			if round == 1 {
				e.cacheWindows.sent(runID, time.Now())
			}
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
		e.recordAcceptedBoundary(t.ID, runID, priorRounds+round, packet)
		if round == 1 {
			if markerErr := plan.writeMarker(nextMarker); markerErr != nil {
				e.markMemoryRefresh(t.ID, runID)
				if nextMarker.Memory != nil {
					nextMarker.Memory.Refresh = true
				}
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
		case <-stuck:
			waitCancel()
			<-settled
			return errStuckDetected
		case <-j.yield:
			j.timings.end()
			yielded = true
			grace := time.NewTimer(yieldGrace)
			select {
			case settleErr := <-settled:
				usageSettled = settleErr == nil
			case <-stuck:
				grace.Stop()
				waitCancel()
				<-settled
				yielded = false
				return errStuckDetected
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
			j.timings.end()
			waitCancel()
			if err != nil {
				return err
			}
			usageSettled = true
		}
		select {
		case <-stuck:
			return errStuckDetected
		case <-j.yield:
			yielded = true
			return errYield
		default:
		}
		if j.planning > 0 {
			return errors.New("plan_first_proposal_required")
		}
		finalText, err = client.FinalResult(j.ctx)
		if err != nil {
			return fmt.Errorf("final result: %w", err)
		}
		if strings.TrimSpace(finalText) == "" {
			return errors.New("empty final result")
		}
		if persistent {
			var rest time.Duration
			var done bool
			finalText, loopFailure, rest, done = j.persist.checkpoint(finalText)
			if done {
				break
			}
			if rest > 0 {
				if err = e.restPersist(j, rest); err != nil {
					return err
				}
			}
			continue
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

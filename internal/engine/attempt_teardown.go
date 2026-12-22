package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// teardown stops the process, drains events and persists the outcome, in that order.
// It returns the attempt's final result.
func (a *attemptRun) teardown(attemptErr error) (result error) {
	e, j, t, p, emp, root, clock, runID, remote, observed := a.e, a.j, a.t, a.p, a.emp, a.root, a.clock, a.runID, a.remote, a.observed
	result = attemptErr
	teardown := time.Now()
	if e.opts.OnRunCleanup != nil {
		e.opts.OnRunCleanup(runID)
	}
	if a.stopNudges != nil {
		a.stopNudges()
	}
	e.blockSteers(j)
	// Fence decisions before process teardown or terminal persistence begins.
	e.cancelRunQuestions(t.ID, runID)
	if a.stopRefresh != nil {
		a.stopRefresh()
	}
	cleanup, cancel := e.cleanupContext()
	defer cancel()
	var cleanupErr error
	if a.client != nil {
		if result != nil || j.ctx.Err() != nil || a.yielded {
			abortErr := a.client.Abort(cleanup)
			if abortErr != nil && cleanup.Err() != nil {
				cleanupErr = errors.Join(cleanupErr, abortErr)
			}
			if a.prompted && abortErr == nil && !a.usageSettled {
				settleCtx, stop := context.WithTimeout(cleanup, 2*time.Second)
				a.usageSettled = a.client.WaitSettled(settleCtx) == nil
				stop()
			}
		}
		// Refresh has joined, so no process snapshot can overwrite this final one.
		statsCtx, stop := context.WithTimeout(cleanup, 2*time.Second)
		if stats, err := a.client.GetSessionStats(statsCtx); err == nil {
			e.emitRunUsage(cleanup, t.ID, runID, stats, a.usageSettled)
		}
		stop()
		cleanupErr = errors.Join(cleanupErr, a.client.Close())
		clock.span("process_stop_ms", teardown, time.Now())
		if result == nil && a.usageSettled && !a.yielded && j.ctx.Err() == nil {
			// An independently failed stream/process is not successful
			// merely because a settle message was parsed before teardown.
			result = a.client.FinalWireError()
		}
	}
	remoteUnknown := false
	if remote && a.remoteReserved {
		proofStart := time.Now()
		proofCtx, stop := context.WithTimeout(cleanup, 5*time.Second)
		var proof json.RawMessage
		var proofErr error
		if a.client == nil || !a.remoteStarted {
			proof, _ = json.Marshal(map[string]any{"cleanup": "not_started", "run_id": runID})
		} else if a.setup.CleanupProof == nil {
			proofErr = piruntime.ErrCleanupUnknown
		} else {
			proof, proofErr = a.setup.CleanupProof(proofCtx)
		}
		stop()
		if proofErr == nil {
			proofErr = e.store.SetRemoteExecutionState(cleanup, runID, a.setup.remoteFence(), "cleaned", proof)
		}
		remoteUnknown = proofErr != nil
		clock.span("remote_proof_ms", proofStart, time.Now())
		if remoteUnknown {
			e.markRemoteUnknown(t.ID, p.Workspace.AuthorityID)
		}
	}
	wip := ""
	if a.finishEvents != nil {
		var streamErr error
		drainStart := time.Now()
		wip, streamErr = a.finishEvents()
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
	case <-a.stuck:
		result, a.yielded, a.finalText = errStuckDetected, false, ""
		if j.ctx.Err() == nil {
			cleanupErr = errors.Join(cleanupErr, e.emit(cleanup, t.ID, runID, "stuck_detected", a.detector.terminal.payload()))
		}
	default:
	}
	if a.prompted && !remoteUnknown {
		e.persistMemoryAttempt(cleanup, j, a.plan, &a.nextMarker, a.promptAccepted)
	}
	// Only a clean yielded Run can safely retry a steer that Pi never
	// emitted as a user message. Terminal/unknown outcomes remain unconfirmed.
	cleanupErr = errors.Join(cleanupErr, e.finishAttemptSteers(cleanup, t.ID, runID, a.yielded && j.ctx.Err() == nil && cleanupErr == nil && !remoteUnknown))
	// Acceptance is not consumption. Commit only after a settled turn and
	// confirmed process/event cleanup; cancellation never moves the cursor.
	if a.prompted && a.usageSettled && cleanupErr == nil && !remoteUnknown && j.ctx.Err() == nil && (result == nil || a.yielded) {
		a.nextMarker.Deliveries = a.prompt.deliveryCursor
		if a.confirmedPi && a.promptAccepted {
			a.nextMarker.PiWitness = a.plan.witnessAccepted(t.ID, a.acceptedPi)
		}
		if markerErr := a.plan.writeMarker(a.nextMarker); markerErr != nil {
			e.markMemoryRefresh(t.ID, runID)
			if a.nextMarker.Memory != nil {
				a.nextMarker.Memory.Refresh = true
			}
			_ = e.emit(cleanup, t.ID, runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
		}
	}
	if a.setup.Cleanup != nil {
		a.setup.Cleanup()
	}
	if j.target != nil {
		cleanupErr = errors.Join(cleanupErr, e.finishBoundRun(cleanup, runID, *j.target, cleanupErr == nil))
	}
	e.baselines.Delete(runID)
	e.usageUncertain.Delete(runID)
	rotation := e.acpRotationAfter(cleanup, j, t, emp, a.plan.dir, a.plan.id, result, cleanupErr == nil && !remoteUnknown && !a.yielded)
	var fallback *modelFallback
	if rotation == nil {
		fallback = e.fallbackAfter(cleanup, j, t, p, emp, runID, result, cleanupErr == nil && !remoteUnknown && !a.yielded)
	}
	if a.plan.taskScope && fallback == nil && rotation == nil && !(a.yielded && j.ctx.Err() == nil && cleanupErr == nil) {
		_ = os.RemoveAll(a.plan.dir) // terminal: nothing will resume a task-scoped session
	}
	e.mu.Lock()
	j.stuck = nil
	delete(e.activeRuns, t.ID)
	e.mu.Unlock()
	if remoteUnknown {
		clock.sample.Outcome = "quarantined"
		a.retainSession = true
		var settled json.RawMessage // a finished turn keeps its real outcome for after cleanup
		if !a.yielded && result == nil && cleanupErr == nil && j.ctx.Err() == nil {
			settled = remoteSettledOutcome(t, emp.ID, a.finalText, a.loopFailure, observed)
		}
		result = errors.Join(result, e.persistRemoteUnknown(cleanup, t, runID, a.setup.remoteFence(), settled))
		return // no terminal task/run state: the authority stays quarantined
	}
	if a.yielded && j.ctx.Err() == nil && cleanupErr == nil {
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
	a.stopBeforeSnap()
	if !a.yielded && j.planning == 0 {
		// Publish the final tree before terminal readers can observe the outcome.
		captureTurnSnapshot(e.store, p, t, root, "after")
	}
	// Snapshot I/O has its own timeout and must not exhaust the settlement budget.
	terminal, cancelTerminal := e.cleanupContext()
	defer cancelTerminal()
	captured := ""
	contextErr := j.ctx.Err()
	if a.client != nil && a.promptAccepted && cleanupErr == nil && !a.yielded && contextErr == nil {
		captured = a.client.CapturedUnconfirmedReply()
	}
	saving := time.Now()
	status, rs, persistErr := e.persistAttemptOutcome(terminal, t, attemptOutcome{
		runID: runID, employeeID: emp.ID, finalText: a.finalText, loopFailure: a.loopFailure,
		wip: wip, captured: captured, observed: observed,
		err: result, cleanupErr: cleanupErr, contextErr: contextErr,
	})
	clock.settled(status, saving, time.Now(), persistErr)
	if contextErr != nil {
		result = nil
	}
	persistErr = errors.Join(persistErr, e.finishCommandOrigin(terminal, runID, j.ctx.Err() != nil || status == core.TaskCancelled, a.prompted && a.usageSettled && cleanupErr == nil && !remoteUnknown && rs == core.RunSettled && persistErr == nil))
	result = errors.Join(result, cleanupErr, persistErr)
	return result
}

package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// runRounds sends each prompt and waits for its settled result.
func (a *attemptRun) runRounds() (err error) {
	e, j, t, p, emp, runID, remote, nativeACP, observed := a.e, a.j, a.t, a.p, a.emp, a.runID, a.remote, a.nativeACP, a.observed
	if !nativeACP && !emp.IsACPEmployee() {
		a.detector = newStuckDetector()
		a.stuck = a.detector.detected
		e.mu.Lock()
		j.stuck = a.detector
		e.mu.Unlock()
		a.stopNudges = e.startStuckWorker(j, runID, a.detector)
	}
	var emitRound func(context.Context, int, int) error
	a.finishEvents, a.stopRefresh, emitRound = e.streamEvents(a.client, t, runID, emp, observed, a.detector, &a.executionStarted)
	releasePrefix, err := e.waitPrefixWarm(j.ctx, t, emp, a.prompt.system, a.rulesSHA, remote, runID, j.timings)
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
	var recheck string
	for round := 1; round <= rounds-priorRounds; round++ {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		if round > 1 {
			if _, err := e.dispatchEmployee(j.ctx, t.AssignedEmployeeID); err != nil {
				a.loopFailure = err.Error()
				break // retain this round's settled reply; do not send another prompt
			}
		}
		if persistent {
			if err = emitRound(j.ctx, priorRounds+round, rounds); err != nil {
				return err
			}
		} else if t.Loop != nil {
			shown, limit := loopProgress(t, priorRounds+round, rounds, a.workflowRan)
			if err = emitRound(j.ctx, shown, limit); err != nil {
				return err
			}
		}
		// Never present a prior round as the final reply if this round is cancelled.
		if round > 1 {
			a.finalText = ""
		}
		turnPrompt := a.prompt.full
		if round > 1 && (persistent || recheck != "") {
			turnPrompt = recheck
			if persistent {
				turnPrompt = "Continue the same task from its last checkpoint. Recheck remaining requirements using the existing conversation and actual results."
			}
			if t.ParentID == "" {
				turnPrompt, err = e.appendQueuedSteers(j.ctx, t.ID, runID, turnPrompt)
				if err != nil {
					return err
				}
			}
		} else if round > 1 {
			turnPrompt = "Continue the same goal and acceptance criteria. Use the previous round's actual findings; correct remaining failures, check again where possible, and finish with exactly one LOOP_STATUS: COMPLETE, LOOP_STATUS: CONTINUE, or LOOP_STATUS: BLOCKED line. Do not repeat already completed work unnecessarily."
		}
		if persistent {
			turnPrompt = j.persist.prompt(turnPrompt)
		}
		var packet memoryBoundary
		packet, err = e.prepareMemoryBoundary(j.ctx, j, t, p, round == 1 && a.plan.kind != sessionDelegated)
		if err != nil {
			return err
		}
		checkpointMarker := a.plan.marker
		if a.promptAccepted {
			checkpointMarker = a.nextMarker
		}
		packet = e.stageMemoryPrompt(j.ctx, j, a.plan, checkpointMarker, packet)
		turnPrompt = packet.appendTo(turnPrompt)
		if round == 1 {
			a.prompt.full = turnPrompt
			a.run.InputPrompt = runInput(t, a.prompt, append(append([]core.InputReference(nil), a.refs...), packet.inputReferences()...), a.plan)
			if err = e.store.UpdateRunInput(j.ctx, runID, a.run.InputPrompt); err != nil {
				return err
			}
			e.emitSessionContext(j.ctx, t.ID, runID, a.plan, a.baseline, len(a.prompt.full))
		}
		var history string
		if !nativeACP && !remote && round == 1 && t.ParentID == "" && a.plan.kind == sessionNewTurn && a.effective.SessionID == a.plan.id {
			history = a.plan.recoveryDigest()
		}
		beforeWrite := func(wirePrompt string) error {
			if err := j.ctx.Err(); err != nil {
				return err
			}
			if a.confirmedPi && round == 1 {
				a.acceptedPi = a.plan.piInput(wirePrompt)
			}
			if err := e.emitPromptInput(j.ctx, t.ID, runID, priorRounds+round, turnPrompt, packet.inputReferences()); err != nil {
				return err
			}
			if t.Loop != nil && !workflowLoop(t) && t.Loop.JobID == "" {
				j.loopSubmitted++ // a failed RPC write cannot prove non-delivery
			}
			j.timings.begin("prompt", runID)
			a.prompted = true // once the RPC write starts, a failed ACK cannot prove non-delivery
			a.usageSettled = false
			if round == 1 {
				e.cacheWindows.sent(runID, time.Now())
			}
			return nil
		}
		disposition, promptErr := e.promptWithAttachments(j.ctx, a.client, t.ID, turnPrompt, round == 1 && a.includeAttachments, a.attachmentErrors, beforeWrite)
		if promptErr != nil {
			var rejected *piruntime.PromptRejected
			if a.prompted && !a.promptAccepted && errors.As(promptErr, &rejected) {
				a.discardClient = true
				a.rejectedHistory = history
			}
			e.markMemoryRefresh(t.ID, runID) // a lost ACK is not delivery evidence
			return promptErr
		}
		if disposition != "accepted" {
			e.markMemoryRefresh(t.ID, runID)
			return fmt.Errorf("unexpected prompt disposition %q", disposition)
		}
		a.promptAccepted = true
		if j.fallback != nil {
			j.fallback.accepted = true
		}
		if err := e.emit(j.ctx, t.ID, runID, "run_prompt_accepted", fmt.Sprintf(`{"round":%d}`, priorRounds+round)); err != nil {
			return fmt.Errorf("record prompt acceptance: %w", err)
		}
		memoryCheckpoint := e.acceptMemoryBoundary(j, packet)
		a.nextMarker.Memory = &memoryCheckpoint
		e.recordAcceptedBoundary(t.ID, runID, priorRounds+round, packet)
		if round == 1 {
			if markerErr := a.plan.writeMarker(a.nextMarker); markerErr != nil {
				e.markMemoryRefresh(t.ID, runID)
				if a.nextMarker.Memory != nil {
					a.nextMarker.Memory.Refresh = true
				}
				if err := e.emit(j.ctx, t.ID, runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`); err != nil {
					return fmt.Errorf("persist session checkpoint warning: %w", errors.Join(markerErr, err))
				}
			}
		}
		if err = a.awaitSettled(); err != nil {
			return err
		}
		if j.planning > 0 {
			return errors.New("plan_first_proposal_required")
		}
		a.finalText, err = a.client.FinalResult(j.ctx)
		if err != nil {
			return fmt.Errorf("final result: %w", err)
		}
		if strings.TrimSpace(a.finalText) == "" {
			return errors.New("empty final result")
		}
		if persistent {
			var rest time.Duration
			var done bool
			a.finalText, a.loopFailure, rest, done = j.persist.checkpoint(a.finalText)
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
			recheck, a.loopFailure = a.checklistOutcome()
			if recheck != "" {
				rounds++
				continue
			}
			break
		}
		failure, done, outcomeErr := e.settledLoopOutcome(j.ctx, t, runID, a.finalText, priorRounds+round, rounds, a.workflowRan)
		if outcomeErr != nil {
			return outcomeErr
		}
		if done {
			a.loopFailure = failure // authoritative reply remains intact
			break
		}
	}
	return nil
}

// Pi's todo_write commits before the tool returns. ACP plan events can still
// be in flight here and are advisory, not a Pi checklist contract.
func (a *attemptRun) checklistOutcome() (prompt, failure string) {
	j, t := a.j, a.t
	if a.nativeACP || t.Kind == core.TaskKindReview || needsCapabilityEscalation(t, a.finalText) || j.ctx.Err() != nil {
		return "", ""
	}
	fromACP := j.fallback != nil && core.IsACPProvider(j.fallback.FromProvider)
	open, err := a.e.store.OpenChecklist(j.ctx, t.ID, fromACP)
	if err != nil {
		return "", "Could not confirm the final checklist state."
	}
	if len(open) == 0 {
		return "", ""
	}
	control, err := a.e.store.TaskControl(j.ctx, t.ID)
	if err != nil || takeoverStopped(control) || j.ctx.Err() != nil {
		return "", "Checklist still open; automatic follow-up stopped."
	}
	if j.checklistRechecked {
		return "", fmt.Sprintf("Completion not confirmed: checklist items %v remain open after re-check.", open)
	}
	j.checklistRechecked = true
	return fmt.Sprintf(`Open checklist positions %v (1-based). Follow the latest request; finish only missing authorized work. Don't repeat side effects. Update todo_write from evidence, explain cancelled or blocked items, and give the final answer.`, open), ""
}

// awaitSettled waits for the current prompt to settle, yield, get stuck or be cancelled.
func (a *attemptRun) awaitSettled() (err error) {
	j := a.j
	waitCtx, waitCancel := context.WithCancel(j.ctx)
	settled := make(chan error, 1)
	go func() { settled <- a.client.WaitSettled(waitCtx) }()
	select {
	case <-j.ctx.Done():
		waitCancel()
		<-settled
		return j.ctx.Err()
	case <-a.stuck:
		waitCancel()
		<-settled
		return errStuckDetected
	case <-j.yield:
		j.timings.end()
		a.yielded = true
		grace := time.NewTimer(yieldGrace)
		select {
		case settleErr := <-settled:
			a.usageSettled = settleErr == nil
		case <-a.stuck:
			grace.Stop()
			waitCancel()
			<-settled
			a.yielded = false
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
		a.usageSettled = true
	}
	select {
	case <-a.stuck:
		return errStuckDetected
	case <-j.yield:
		a.yielded = true
		return errYield
	default:
	}
	return nil
}

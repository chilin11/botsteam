package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
			cause = store.PreRunRuntimeCheck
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
		release = sync.OnceFunc(release)
		attemptErr := e.attempt(j, t, p, emp, root, coldPi, clock, release)
		if attemptErr == errLoopReset || errors.Is(attemptErr, errYield) || attemptErr == errPiHistoryLost || errors.Is(attemptErr, errModelFallback) || errors.Is(attemptErr, errACPRotation) {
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
		if attemptErr == errLoopReset {
			if err = e.waitLoopReset(j); err != nil {
				return err
			}
			clock = newAttemptClock(j, true)
			continue
		}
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

var errDependencyFailed = errors.New("upstream dependency did not complete")

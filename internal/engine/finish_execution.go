package engine

import (
	"errors"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// finishExecution handles errors escaping the attempt loop. An earlier terminal
// decision is never rewritten; the store verifies no Run exists before tagging startup.
func (e *Engine) finishExecution(j *job, t *core.Task, cause store.PreRunFailure, result error) error {
	if result == nil && j.ctx.Err() == nil {
		return nil
	}
	if errors.Is(result, errRemoteQuarantined) {
		return result // unknown remote cleanup is NOT terminal; see AcknowledgeRemoteCleanup
	}
	cleanup, cancel := e.cleanupContext()
	defer cancel()
	status, rs := core.TaskFailed, core.RunFailed
	summary := "Execution failed before a final result"
	startup := true
	switch {
	case j.ctx.Err() != nil:
		startup = false
		status, rs = core.TaskCancelled, core.RunAborted
		summary = "[WIP] Cancelled before execution or while queued; no verified final result"
		if errors.Is(result, j.ctx.Err()) {
			result = nil
		}
	case errors.Is(result, errDependencyInterrupted):
		startup = false
		summary = "Not executed: upstream was interrupted by the user"
	case errors.Is(result, errDependencyFailed):
		startup = false
		summary = "Not executed: " + strings.TrimPrefix(result.Error(), errDependencyFailed.Error()+": ")
	case errors.Is(result, remotessh.ErrOffline):
		cause = store.PreRunWorkspaceOffline
		summary = remoteOfflineSummary("remote workspace unavailable") // keep the reconnect action, not the raw SSH error
	case errors.Is(result, ErrModelNotConfigured):
		cause = store.PreRunModelMissing
		summary = "No model configured: add a model service in Settings → Providers, then send again"
	case errors.Is(result, errMainHandover):
		cause = store.PreRunSessionHandover
		summary = "Task did not start: " + errMainHandover.Error()
	case errors.Is(result, errPromptPreparation):
		cause = store.PreRunPromptPrepare
		summary = "Task did not start: " + errPromptPreparation.Error()
	case errors.Is(result, ErrContextBusy):
		cause = store.PreRunSessionBusy
		summary = "Task did not start: conversation is busy; wait for cleanup and retry"
	case cause == store.PreRunRuntimeCheck:
		summary = "Task did not start: runtime checks failed; check the selected Bot and workspace"
	}
	h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "", "Inspect workspace; test results not verified", 1)
	// A Run created by the attempt must not stay "starting" forever when its own
	// terminal write failed; the store closes it only if still unfinished.
	e.mu.Lock()
	runID := j.runID
	e.mu.Unlock()
	if startup {
		return errors.Join(result, e.store.FinalizeStartupFailure(cleanup, t.ID, runID, summary, h, cause))
	}
	return errors.Join(result, e.store.FinalizeTask(cleanup, t.ID, runID, status, rs, summary, "", h))
}

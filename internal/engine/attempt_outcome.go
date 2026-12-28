package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

type attemptOutcome struct {
	runID, employeeID, finalText, loopFailure, wip, captured string
	observed                                                 *observedChanges
	err, cleanupErr, contextErr                              error
}

func (e *Engine) persistAttemptOutcome(ctx context.Context, t *core.Task, out attemptOutcome) (core.TaskStatus, core.RunStatus, error) {
	rs := core.RunSettled
	status, summary, reason := settledTerminal(t, out.finalText, out.loopFailure)
	var failure *piruntime.Failure
	var typed *core.PiFailure
	if errors.As(out.err, &failure) {
		typed = &core.PiFailure{Source: failure.Source, Code: failure.Code, Kind: failure.Kind, Detail: failure.Detail, Status: failure.Status, ResetSeconds: failure.ResetSeconds}
	}
	if out.err != nil || out.cleanupErr != nil {
		status, rs = core.TaskFailed, core.RunFailed
		reason = piruntime.RedactDiagnostic(fmt.Sprint(errors.Join(out.err, out.cleanupErr)))
		summary = offlineOr(out.err, reason, store.BoundText("Execution failed: "+reason, 8192))
	}
	captured := ""
	if out.captured != "" && out.cleanupErr == nil && typed.UnconfirmedCompletion() {
		// The caller already checked local/remote cleanup and that the
		// prompt was accepted, but the assistant message is not a receipt.
		captured = out.captured
		status, rs = core.TaskInterrupted, core.RunFailed
		summary = "Reply captured, but Pi did not confirm completion after an oversized output record. Inspect results and command receipts before retrying."
	}
	if errors.Is(out.err, errStuckDetected) {
		status, rs = core.TaskFailed, core.RunFailed
		captured, out.finalText, typed = "", "", nil
		reason = errStuckDetected.Error()
		summary = "Execution stopped after repeated tool calls without progress. Inspect existing changes and unresolved work before retrying."
	}
	if out.contextErr != nil {
		captured = ""
		status, rs = core.TaskCancelled, core.RunAborted
		reason = out.contextErr.Error()
		summary = store.BoundText("[WIP; unverified streaming preview]\n"+out.wip, 8192)
		if strings.TrimSpace(out.wip) == "" {
			summary = "[WIP] Cancelled; no streamed text was observed. Inspect workspace before retry."
		}
	}
	h := outputHandoff(t.ID, out.employeeID, summary)
	// The event pump has been joined before this call.
	h.ChangedFiles, h.TestEvidence = out.observed.files, out.observed.evidence()
	// Only a member's own settled reply carries a conclusion.
	if t.ParentID != "" && out.err == nil && out.cleanupErr == nil && out.contextErr == nil && out.loopFailure == "" {
		h.Headline = replyHeadline(out.finalText)
	}
	if status != core.TaskCompleted {
		const unresolved = "Run did not deliver verified acceptance; inspect command receipts and recheck the workspace."
		h.UnresolvedIssues = store.BoundText(unresolved+" "+reason, 2048)
	}
	var diagnosis *core.PiFailure
	if status == core.TaskFailed || captured != "" {
		diagnosis = typed
	}
	var err error
	if captured != "" {
		err = e.store.FinalizeTaskWithUnconfirmedReply(ctx, t.ID, out.runID, summary, reason, h, captured, diagnosis)
	} else {
		version := out.observed.version()
		if status == core.TaskCompleted && out.observed.reads != nil && version.Workspace != "" {
			version.CitedReads = out.observed.reads.cited(out.finalText)
		}
		err = e.store.FinalizeDelivery(ctx, t.ID, out.runID, status, rs, summary, reason, h, out.finalText, diagnosis, version)
	}
	return status, rs, err
}

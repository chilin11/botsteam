package engine

import (
	"context"
	"encoding/json"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// remoteSettled is the terminal outcome of a Run whose model turn settled
// cleanly while its remote tool session's cleanup receipt was unreadable (the
// SSH link dropped right at teardown). It is persisted with the quarantined
// execution and applied only after cleanup is confirmed, so dependents and the
// Leader receive the real reply rather than a "[WIP] connection lost" stub.
type remoteSettled struct {
	Status    core.TaskStatus       `json:"status"`
	RunStatus core.RunStatus        `json:"run_status"`
	Summary   string                `json:"summary"`
	Reason    string                `json:"reason,omitempty"`
	Handoff   *core.HandoffContract `json:"handoff"`
	Reply     string                `json:"reply"`
}

// Keep the closing checks in the member summary before its first size limit.
// task_result still uses the terminal marker to distinguish a partial summary.
func settledSummary(t *core.Task, text string) string {
	const marker = "\n[bounded]"
	if t.ParentID != "" && len(text) > 8192 {
		return recapExcerpt(text, 8192-len(marker)) + marker
	}
	return store.BoundText(text, 8192)
}

// settledTerminal is the clean-turn status shared by local and remote finalization.
func settledTerminal(t *core.Task, finalText, loopFailure string) (core.TaskStatus, string, string) {
	status, reason := core.TaskCompleted, ""
	summary := loopSummary(t, loopFailure, settledSummary(t, strings.TrimSpace(finalText)))
	if needsCapabilityEscalation(t, summary) {
		status = core.TaskFailed // model turn settled, but its work is not a successful dependency
		reason = "Capability escalation requested; see the persisted delivery"
	}
	if loopFailure != "" {
		status, reason = core.TaskFailed, loopFailure
		summary = settledSummary(t, loopFailure+"\n"+strings.TrimSpace(finalText))
	}
	return status, summary, reason
}

// remoteSettledOutcome mirrors the clean local finalization of attempt().
func remoteSettledOutcome(t *core.Task, employeeID, finalText, loopFailure string, observed *observedChanges) json.RawMessage {
	status, summary, reason := settledTerminal(t, finalText, loopFailure)
	h := outputHandoff(t.ID, employeeID, summary)
	h.ChangedFiles, h.TestEvidence = observed.files, observed.evidence()
	if t.ParentID != "" && loopFailure == "" {
		h.Headline = replyHeadline(finalText)
	}
	if status != core.TaskCompleted {
		h.UnresolvedIssues = store.BoundText("Run did not deliver verified acceptance; inspect command receipts and recheck the workspace. "+reason, 2048)
	}
	raw, err := json.Marshal(remoteSettled{Status: status, RunStatus: core.RunSettled, Summary: summary, Reason: reason, Handoff: h, Reply: finalText})
	if err != nil {
		return nil
	}
	return raw
}

func decodeRemoteSettled(raw json.RawMessage) (remoteSettled, bool) {
	var out remoteSettled
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil || out.Handoff == nil || out.RunStatus != core.RunSettled ||
		(out.Status != core.TaskCompleted && out.Status != core.TaskFailed) || len(out.Summary) > 8192 {
		return remoteSettled{}, false
	}
	return out, true
}

// finalizeQuarantined ends a quarantined task once cleanup is settled: with
// its saved real outcome when the turn had finished, otherwise as interrupted.
func (e *Engine) finalizeQuarantined(ctx context.Context, taskID, runID, epoch, summary, reason string, h *core.HandoffContract) error {
	raw, err := e.store.RemoteSettled(ctx, runID, epoch)
	if err != nil {
		return err
	}
	if out, ok := decodeRemoteSettled(raw); ok {
		return e.store.FinalizeTaskWithReply(ctx, taskID, runID, out.Status, out.RunStatus, out.Summary, out.Reason, out.Handoff, out.Reply)
	}
	return e.store.FinalizeTask(ctx, taskID, runID, core.TaskInterrupted, core.RunAborted, summary, reason, h)
}

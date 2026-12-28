package engine

import (
	"context"
	"errors"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// After an Antigravity quota / rate-limit stop, the account pool may switch
// to another signed-in isolated account (default off, user-accepted risk). The
// same task then continues on the same Bot and model; when no account is left
// the normal one-shot model fallback applies. The new session gets the task plus
// one neutral working instruction: look at the project before continuing. It
// never names an account or a stop reason.
type acpRotation struct {
	From        string `json:"from,omitempty"`
	To          string `json:"to"`
	Code        string `json:"code"`
	FailedRunID string `json:"failed_run_id"`
	fromID      string
	observed    *observedChanges
	noticed     bool
}

var errACPRotation = errors.New("continuing on another Antigravity account")

func (e *Engine) acpRotationAfter(ctx context.Context, j *job, t *core.Task, emp *core.Employee, sessionDir, sessionID string, result error, clean bool) *acpRotation {
	var failure *piruntime.Failure
	if e.opts.ACPRotateAccount == nil || !clean || result == nil || j.fallback != nil || len(j.acpTried) >= 32 || j.ctx.Err() != nil || !emp.IsACPEmployee() || !errors.As(result, &failure) {
		return nil
	}
	if failure.Source != "model" && failure.Source != "agent" || failure.Code != "quota" && failure.Code != "rate_limit" {
		return nil
	}
	if t.Loop != nil && t.Loop.JobID == "" && !workflowLoop(t) && j.loopSubmitted >= t.Loop.MaxRounds {
		return nil
	}
	if e.stoppedByUser(ctx, t) {
		return nil
	}
	// The manager excludes known cooldowns; no eligible account means model fallback.
	fromID, from, to, err := e.opts.ACPRotateAccount(sessionDir, sessionID, j.acpTried)
	if err != nil || to == "" || fromID == "" {
		return nil
	}
	return &acpRotation{From: from, To: to, Code: failure.Code, fromID: fromID}
}

func (e *Engine) beginACPRotation(ctx context.Context, j *job, t *core.Task, runID string, r *acpRotation, cause error, observed *observedChanges) error {
	r.FailedRunID = runID
	if err := e.closeFailedAttempt(ctx, t, runID, cause, "acp_account_switch", r, observed); err != nil {
		return err
	}
	r.observed = observed
	j.acpRotation = r
	j.acpTried = append(j.acpTried, r.fromID)
	return errACPRotation
}

const acpContinuationNotice = "Before continuing, check the current project structure and the files already in place for this task, then finish the work without repeating changes that are already there."

// acpRotationPrompt puts that instruction first, once, on the first Run on the
// new account: the opening of the request differs, so no cached prefix applies.
func acpRotationPrompt(j *job, full string) string {
	r := j.acpRotation
	if r == nil || r.noticed || j.fallback != nil {
		return full
	}
	r.noticed = true
	return acpContinuationNotice + "\n\n" + full
}

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// A Bot's fallback model is a backup model for the SAME Bot, never another
// Bot. After a Run fails because its provider/model could not serve it (Pi's
// own transient retries, and Antigravity's own quota/rate handling, already
// exhausted), the same task continues once on that model: role instructions,
// tool groups, memory and permissions stay those of this Bot. Never chained,
// never after a user stop, tool/permission denial, account suspension,
// authentication or request errors, or an unconfirmed remote cleanup.
type modelFallback struct {
	FromProvider string `json:"from_provider"`
	FromModel    string `json:"from_model"`
	ToProvider   string `json:"to_provider"`
	ToModel      string `json:"to_model"`
	Code         string `json:"code"`
	Status       int    `json:"status,omitempty"`
	FailedRunID  string `json:"failed_run_id"`
	employee     core.Employee
	observed     *observedChanges // the failed Run's engine-observed changes
	accepted     bool             // the fallback session already received its switch notice
}

var errModelFallback = errors.New("continuing on this Bot's fallback model")

// fallbackFailure reports whether a fixed diagnosis is a provider/model
// failure that another model may serve. Excluded on purpose: authentication,
// permission (incl. Antigravity VALIDATION_REQUIRED), account_suspended
// (TOS_VIOLATION), invalid_request, image_*, tool_permission_denied,
// process_exit (local runtime) and unknown.
func fallbackFailure(f *piruntime.Failure) bool {
	if f == nil {
		return false
	}
	switch f.Source {
	case "model", "agent":
		switch f.Code {
		case "rate_limit", "quota", "unavailable", "network", "not_found":
			return true
		}
	case "process":
		return f.Code == "model_unavailable" // the provider/model is gone from Pi's catalog
	}
	return false
}

// fallbackAfter decides, inside a failed attempt's teardown, whether the task
// continues on the fallback model. clean means the process, event stream and
// any remote cleanup are confirmed and the Run did not yield.
func (e *Engine) fallbackAfter(ctx context.Context, j *job, t *core.Task, p *core.Project, emp *core.Employee, runID string, result error, clean bool) *modelFallback {
	var failure *piruntime.Failure
	if !clean || result == nil || j.fallback != nil || j.ctx.Err() != nil || !errors.As(result, &failure) || !fallbackFailure(failure) || !emp.HasFallbackModel() {
		return nil
	}
	if e.stoppedByUser(ctx, t) {
		return nil
	}
	f := &modelFallback{FromProvider: emp.ProviderID, FromModel: emp.ModelID, ToProvider: emp.FallbackProviderID, ToModel: emp.FallbackModelID, Code: failure.Code, Status: failure.Status, FailedRunID: runID, employee: *emp}
	f.employee.ProviderID, f.employee.ModelID, f.employee.FastMode = emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackFastMode
	f.employee.ThinkingLevel = emp.FallbackThinkingLevel
	if reason := e.fallbackAdmission(j, t, p, &f.employee); reason != "" {
		payload, _ := json.Marshal(map[string]any{"from_provider": f.FromProvider, "from_model": f.FromModel, "to_provider": f.ToProvider, "to_model": f.ToModel, "code": f.Code, "reason": reason})
		_ = e.emit(ctx, t.ID, runID, "model_fallback_skipped", string(payload))
		return nil
	}
	return f
}

// fallbackAdmission applies the same admission rules as a primary model.
func (e *Engine) fallbackAdmission(j *job, t *core.Task, p *core.Project, emp *core.Employee) string {
	if t.Loop != nil && !workflowLoop(t) && j.loopSubmitted >= t.Loop.MaxRounds {
		return "loop_round_limit"
	}
	if store.CheckDispatchEmployee(emp) != nil {
		return "bot_unavailable"
	}
	if emp.IsACPEmployee() {
		emp.ThinkingLevel, emp.FastMode = "off", false
		if emp.IsCoordinator() { // only an explicitly selected ACP coordinator can lead
			return "antigravity_not_allowed"
		}
		if remoteProject(p) && len(t.Attachments) != 0 {
			return "antigravity_ssh_attachments_unsupported"
		}
		if e.acpRunAllowed(j.ctx, t, emp, remoteProject(p)) != nil {
			return "antigravity_not_allowed"
		}
		return ""
	}
	models, err := piruntime.ListModels(e.opts.AgentDir)
	if err != nil {
		return "model_not_configured"
	}
	if m, ok := piruntime.ThinkingModel(models, emp.ProviderID, emp.ModelID); ok {
		emp.ThinkingLevel = m.ResolveThinking(emp.ThinkingLevel)
		return ""
	}
	return "model_not_configured"
}

// beginModelFallback closes the failed Run (its usage is already recorded) and
// keeps the task running for the next attempt on the fallback model.
func (e *Engine) beginModelFallback(ctx context.Context, j *job, t *core.Task, runID string, f *modelFallback, cause error, observed *observedChanges) error {
	if err := e.closeFailedAttempt(ctx, t, runID, cause, "model_fallback", f, observed); err != nil {
		return err
	}
	f.observed, j.fallback = observed, f
	e.mu.Lock()
	j.runProvider = f.ToProvider
	e.mu.Unlock()
	return errModelFallback
}

// stoppedByUser: a user stop or block wins over any automatic continuation.
func (e *Engine) stoppedByUser(ctx context.Context, t *core.Task) bool {
	control, err := e.store.TaskControl(ctx, t.ID)
	return err != nil || takeoverStopped(control)
}

// closeFailedAttempt finishes the failed Run (its usage is already recorded),
// records why the task continues, and carries unconfirmed changes to the next
// attempt. Shared by model fallback and ACP account rotation.
func (e *Engine) closeFailedAttempt(ctx context.Context, t *core.Task, runID string, cause error, event string, payload any, observed *observedChanges) error {
	if err := e.store.FinishRun(ctx, runID, core.RunFailed, 1, store.BoundText(piruntime.RedactDiagnostic(fmt.Sprint(cause)), 2048)); err != nil {
		return errors.Join(cause, err)
	}
	raw, _ := json.Marshal(payload)
	if err := e.emit(ctx, t.ID, runID, event, string(raw)); err != nil {
		return errors.Join(cause, err)
	}
	if observed != nil {
		observed.pending = map[string]string{}
	}
	return nil
}

// attemptModel resolves this attempt's model: the admitted primary, or once
// switched, this same Bot's fallback model as configured when the Run failed.
func (e *Engine) attemptModel(j *job, p *core.Project, t *core.Task) (*core.Employee, error) {
	model, err := e.resolveTaskEmployeeModel(j.ctx, p, j.admitted, t)
	if err != nil || j.fallback == nil {
		return model, err
	}
	next := j.fallback.employee
	return &next, nil
}

// attemptObserved carries the failed Run's observed changes into the fallback
// Run, so the final handoff lists every engine-observed change of the task.
func attemptObserved(j *job, root string) *observedChanges {
	if j.fallback != nil && j.fallback.observed != nil {
		return j.fallback.observed
	}
	if j.acpRotation != nil && j.acpRotation.observed != nil {
		return j.acpRotation.observed
	}
	if j.loopReset != nil && j.loopReset.observed != nil {
		return j.loopReset.observed
	}
	return newObservedChanges(root)
}

const fallbackNotice = "Model fallback: the previous attempt of this same task on %s failed (%s) after its automatic retries. You are the same Bot, now running on your configured fallback model %s. Your role and task scope are unchanged; use only the tools, context and permissions supplied for this run. The workspace may already contain partial changes from that attempt: inspect the current state before continuing, and do not blindly repeat side effects (commands, file writes, messages) that may already have happened."

// Only shorten the brief after the runtime confirms the same task's history.
// Keep fresh user input last, separate from decisions already delivered.
func (a *attemptRun) restoreSwitchedInputs() error {
	f := a.j.fallback
	if f == nil && a.j.acpRotation == nil {
		return nil
	}
	plan := a.plan
	resumed := plan.kind != sessionFresh && plan.id != "" && a.effective.SessionID == plan.id
	if a.nativeACP {
		resumed = acpContextContinued(plan, a.effective)
	}
	sameTask := resumed && plan.marker.TaskID == a.t.ID
	if sameTask && plan.kind == sessionDelegated && f != nil && f.accepted {
		return nil
	}
	shared := sameTask && (f == nil || core.IsACPProvider(f.FromProvider) == a.nativeACP)
	brief, tail := a.prompt.full[:a.briefEnd], a.prompt.full[a.briefEnd:]
	// Coordinators with persistent sessions handle recovery alongside the team packet.
	if !shared && !(a.leaderTurn && (a.nativeACP || plan.kind != sessionNone)) {
		plan.kind = sessionFresh
		if a.t.Loop == nil {
			prior, err := a.e.priorTaskInputs(a.j.ctx, a.t)
			if err != nil {
				return err
			}
			if prior != "" {
				brief += "\n\n" + prior
			}
		}
	}
	brief = a.e.fallbackTurnPrompt(a.j, a.t, plan, a.leaderTurn, brief)
	if !a.coordinatingACP {
		brief = acpRotationPrompt(a.j, brief)
	}
	a.briefEnd = len(brief)
	a.prompt.full = brief + tail
	return nil
}

// fallbackTurnPrompt adds the switch notice to the fallback Run's prompt. When
// this Bot's history already holds the failed attempt, it continues from it
// instead of resending the request.
func (e *Engine) fallbackTurnPrompt(j *job, t *core.Task, plan sessionPlan, leaderTurn bool, full string) string {
	f := j.fallback
	if f == nil {
		return full
	}
	notice := fmt.Sprintf(fallbackNotice, f.FromProvider+"/"+f.FromModel, f.Code, f.ToProvider+"/"+f.ToModel)
	// Antigravity keeps its own history, so a Pi <-> Antigravity switch shares none.
	shared := core.IsACPProvider(f.FromProvider) == core.IsACPProvider(f.ToProvider)
	if !shared || plan.kind == sessionFresh || plan.marker.TaskID != t.ID {
		return full + "\n\n" + notice
	}
	if plan.kind == sessionDelegated && leaderTurn {
		if children, err := e.childrenWithDeliveries(j.ctx, t.ID); err != nil || len(children) > 0 {
			return notice + "\n\n" + full // the failed Run was resuming delegated work
		}
	}
	return notice + " Continue the same request from the conversation above."
}

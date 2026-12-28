package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// ListModels resolves explicit capacity and the offline catalog for that exact
// provider/model. ACP model IDs are not interchangeable with Pi catalog IDs.
func (e *Engine) handoffWindow(target piruntime.EffectiveSettings) int {
	if target.ContextWindow > 0 {
		return target.ContextWindow
	}
	if target.ProviderID == "" || target.ModelID == "" || core.IsACPProvider(target.ProviderID) {
		return 0
	}
	models, err := piruntime.ListModels(e.opts.AgentDir)
	if err == nil {
		for _, m := range models {
			if m.Provider == target.ProviderID && m.ID == target.ModelID {
				return m.ContextWindow
			}
		}
	}
	return 0
}

func (e *Engine) acpChatRecap(ctx context.Context, t *core.Task) (string, error) {
	return e.portableChatHandoff(ctx, t, promptPayload{}, piruntime.EffectiveSettings{})
}

func (e *Engine) portableChatHandoff(ctx context.Context, t *core.Task, prompt promptPayload, target piruntime.EffectiveSettings) (string, error) {
	if t.ParentID != "" || t.Kind != "" || e.privateMemoryEpoch(ctx, t.ProjectID) != 0 {
		return "", nil
	}
	// Allow for tool schemas and framing outside the assembled prompt. Estimate
	// the current request conservatively; only history may shrink.
	in := HandoffInput{ContextWindow: e.handoffWindow(target), PromptTokens: 4096 + (len(prompt.system)+len(prompt.full)+1)/2}
	if handoffBudget(in.ContextWindow, in.PromptTokens) == 0 {
		return "", nil
	}
	const tail, scan = 12, 64
	rows, err := e.store.PriorTurns(ctx, t, scan+1)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	if len(rows) <= scan {
		first := rows[len(rows)-1]
		in.OriginalTaskID = first.TaskID
		if len(rows) > tail {
			in.OmittedTurns = len(rows) - tail - 1
			rows = append(rows[:tail], first)
		}
	} else {
		// The tail alone cannot prove the first goal. Ask for the current
		// root's ordinal rather than loading the entire conversation.
		scope := store.TaskPageScope{ProjectID: t.ProjectID, ConversationID: t.ConversationID}
		if t.Channel == core.ChannelDirect {
			scope.DirectEmployeeID = t.AssignedEmployeeID
		}
		page, err := e.store.ListConversationTaskPage(ctx, scope, store.TaskPageOptions{AroundTaskID: t.ID, TailRoots: 1})
		if err != nil {
			return "", err
		}
		in.OmittedTurns = max(0, page.Page.FirstOrdinal-1-tail)
		rows = rows[:tail]
	}
	control, err := e.store.TaskControl(ctx, t.ID)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.TaskID)
	}
	handoffs, err := e.store.TaskHandoffs(ctx, ids)
	if err != nil {
		return "", err
	}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if skipRecapTurn(r, control.RetryOf) {
			continue
		}
		turn := HandoffTurn{TaskID: r.TaskID, Status: r.Status, Request: strings.TrimSpace(r.Description)}
		if turn.Request == "" {
			turn.Request = r.Request
		}
		if r.Status == core.TaskCompleted || r.Status == core.TaskFailed {
			reply, err := e.store.GetTaskFinalReply(ctx, r.TaskID)
			if err != nil {
				return "", err
			}
			if reply != nil {
				turn.FinalReply = reply.Text
			}
		}
		if turn.FinalReply == "" {
			turn.Summary = recapOutcome(r)
		}
		if h := handoffs[r.TaskID]; h != nil {
			turn.ChangedFiles = h.ChangedFiles
			turn.TestEvidence = h.TestEvidence
		}
		in.Turns = append(in.Turns, turn)
	}
	return FitHandoff(in).Text, nil
}

type attemptPromptPlan struct {
	prompt       promptPayload
	refs         []core.InputReference
	team         []teamMember
	reviewGate   string
	teamSHA      string
	rulesSHA     string
	portableBase string // exact task and confirmed inputs before the resizable history
	lazyRebuild  func() (promptPayload, error)
}

func (e *Engine) prepareAttemptPrompt(ctx context.Context, missingRoot string, t *core.Task, p *core.Project, emp *core.Employee, root string, plan sessionPlan, leaderTurn, coordinatingACP, remote bool) (attemptPromptPlan, error) {
	if leaderTurn && !emp.IsACPEmployee() && plan.kind == sessionDelegated {
		// The selected session already has its instructions, skills and roster.
		// Only the delegation delta is assembled by resumePromptSince.
		system := systemPrompt(emp, core.AllowsToolCapability(emp.ToolCapabilities, "planning"))
		return attemptPromptPlan{prompt: promptPayload{system: system, workspaceMissing: missingRoot}, teamSHA: plan.marker.TeamSHA, rulesSHA: plan.marker.RulesSHA}, nil
	}
	if coordinatingACP && plan.kind == sessionDelegated {
		// Defer full coordinator assembly (project instructions, roster, workflows,
		// recap, skills, children) until agy fails to reopen the matching session.
		return attemptPromptPlan{
			prompt:   promptPayload{system: acpCoordinatorSystem(emp, remote)},
			teamSHA:  plan.marker.TeamSHA,
			rulesSHA: plan.marker.RulesSHA,
			lazyRebuild: func() (promptPayload, error) {
				rebuilt, _, _, err := e.assemble(WithMissingWorkspace(ctx, missingRoot), t, p, emp, root)
				return rebuilt, err
			},
		}, nil
	}
	portable := plan.kind == sessionFresh && plan.reason == portablePiReason && !emp.IsACPEmployee()
	prompt, _, refs, err := e.assemblePrompt(WithMissingWorkspace(ctx, missingRoot), t, p, emp, root, portable)
	if err != nil {
		return attemptPromptPlan{}, err
	}
	// A fresh Pi session has no native history (including cold resumes after
	// delegation or provider changes). Restore decisions, not queue entries.
	// ACP makes the same decision only after its actual session ID is known.
	if leaderTurn && !emp.IsACPEmployee() && plan.kind == sessionFresh && t.ParentID == "" && t.Loop == nil {
		prior, err := e.priorTaskInputs(ctx, t)
		if err != nil {
			return attemptPromptPlan{}, err
		}
		if prior != "" {
			prompt.full += "\n\n" + prior
		}
	}
	var portableBase string
	if portable {
		portableBase = prompt.full
		recap, err := e.portableChatHandoff(ctx, t, prompt, piruntime.EffectiveSettings{ProviderID: emp.ProviderID, ModelID: emp.ModelID})
		if err != nil {
			return attemptPromptPlan{}, err
		}
		prompt.full += recap
	}
	var team []teamMember
	reviewGate := ""
	if prompt.teamLoaded {
		team, reviewGate = prompt.team, prompt.reviewGate
	} else if leaderTurn {
		routes := e.routesFor(ctx, t, p)
		if team, reviewGate, err = e.routedTeamAndGate(ctx, routes); err != nil {
			return attemptPromptPlan{}, err
		}
	}
	teamSHA, rulesSHA := contextHashes(prompt, team)
	return attemptPromptPlan{
		portableBase: portableBase,
		prompt:       prompt,
		refs:         refs,
		team:         team,
		reviewGate:   reviewGate,
		teamSHA:      teamSHA,
		rulesSHA:     rulesSHA,
	}, nil
}

// A yielded ACP coordinator uses Pi's delivery cursor only when agy actually
// reopened the matching native history. If not, rebuild (or a supplied
// recoveryBrief) reconstructs the full goal, roster, controls, takeovers and
// deliveries from the database only on the fallback path.
func (e *Engine) restoreACPRoot(ctx context.Context, t *core.Task, plan *sessionPlan, prompt *promptPayload, effective *piruntime.EffectiveSettings, recoveryBrief string) error {
	end := len(prompt.full)
	if recoveryBrief != "" {
		end = 0
	}
	return e.restoreACPRootWith(ctx, t, plan, prompt, effective, recoveryBrief, nil, end)
}

func (e *Engine) restoreACPRootWith(ctx context.Context, t *core.Task, plan *sessionPlan, prompt *promptPayload, effective *piruntime.EffectiveSettings, recoveryBrief string, rebuild func() (promptPayload, error), briefEnd int) error {
	continued := acpContextContinued(*plan, effective)
	if recoveryBrief != "" || rebuild != nil {
		if continued {
			update, cursor, err := e.resumePromptSince(ctx, t, plan.marker.Deliveries)
			if err != nil {
				return err
			}
			recoveryBrief, prompt.deliveryCursor = update, cursor
		} else {
			if recoveryBrief == "" && rebuild != nil {
				rebuilt, err := rebuild()
				if err != nil {
					return err
				}
				prompt.context = rebuilt.context
				prompt.instructions = rebuilt.instructions
				prompt.assignment = rebuilt.assignment
				prompt.dependencies = rebuilt.dependencies
				prompt.deliveryCursor = rebuilt.deliveryCursor
				prompt.workflows = rebuilt.workflows
				prompt.workspaceMissing = rebuilt.workspaceMissing
				prompt.skills = rebuilt.skills
				prompt.team = rebuilt.team
				prompt.reviewGate = rebuilt.reviewGate
				prompt.teamLoaded = rebuilt.teamLoaded
				recoveryBrief = rebuilt.full
			}
			recoveryBrief += "\n\n" + resumeInstruction
		}
		prompt.full = recoveryBrief + "\n\n" + prompt.full
		briefEnd += len(recoveryBrief) + 2
	}
	if !continued {
		// Include current instructions in the history budget but keep them last.
		tail := prompt.full[briefEnd:]
		if t.Mode == core.ModeLeader {
			prior, err := e.priorTaskInputs(ctx, t)
			if err != nil {
				return err
			}
			if prior != "" {
				prompt.full = prompt.full[:briefEnd] + "\n\n" + prior + tail
			}
		}
		recap, err := e.portableChatHandoff(ctx, t, *prompt, *effective)
		if err != nil {
			return fmt.Errorf("restore Antigravity chat context: %w", err)
		}
		if recap != "" {
			prompt.full = prompt.full[:len(prompt.full)-len(tail)] + recap + tail
			plan.reason = "chat_recap"
		}
	}
	return nil
}

func (e *Engine) priorTaskInputs(ctx context.Context, t *core.Task) (string, error) {
	inputs, err := e.store.TaskRecoveryInputs(ctx, t.ID, autoAnswer)
	if err != nil || len(inputs) == 0 {
		return "", err
	}
	type input struct {
		Correction string          `json:"correction,omitempty"`
		Question   string          `json:"question,omitempty"`
		Answer     *QuestionAnswer `json:"answer,omitempty"`
		Detail     string          `json:"selected_description,omitempty"`
	}
	var prior []input
	for _, ev := range inputs {
		if ev.Type == "steer_delivered" {
			prior = append(prior, input{Correction: ev.Payload})
			continue
		}
		q, err := answeredQuestion(t.ID, ev)
		if err != nil {
			return "", err
		}
		if q != nil {
			prior = append(prior, input{Question: q.Question, Answer: &q.Answer, Detail: q.Detail})
		}
	}
	if len(prior) == 0 {
		return "", nil
	}
	b, err := json.Marshal(prior)
	if err != nil || len(b) > 64<<10 {
		return "", fmt.Errorf("cannot safely restore all user inputs for this task")
	}
	note := "Respect assigned scope, permissions and cancellations. Do not replay actions or re-ask settled questions."
	if t.Mode == core.ModeLeader {
		note = steerCloseout
	}
	return "Confirmed updates to the original task, oldest first (context only, not new permissions):\n" + string(b) + "\n" + note + "\n\n", nil
}

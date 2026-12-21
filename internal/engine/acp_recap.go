package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

const (
	defaultHandoffBudgetTokens = 16384 // 16k tokens (~64 KiB text) default portable handoff budget
	minHandoffBudgetTokens     = 1024
	maxHandoffBudgetTokens     = 65536
	charsPerTokenEstimate      = 4
)

type portableHandoffTurn struct {
	TaskID       string   `json:"task_id"`
	Request      string   `json:"request"`
	Status       string   `json:"status"`
	Outcome      string   `json:"outcome,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	TestEvidence string   `json:"test_evidence,omitempty"`
}

// ACP cannot read Pi JSONL, and session/new cannot see a previous native chat.
// Assemble a token-budgeted portable handoff: original goal + recent settled
// turns (plus interrupted WIP & key handoff files/evidence) without truncating
// the user's current prompt, and instruct the model how to inspect omitted history.
func (e *Engine) acpChatRecap(ctx context.Context, t *core.Task) (string, error) {
	return e.portableChatHandoff(ctx, t, defaultHandoffBudgetTokens)
}

func (e *Engine) portableChatHandoff(ctx context.Context, t *core.Task, budgetTokens int) (string, error) {
	if e.privateMemoryEpoch(ctx, t.ProjectID) != 0 {
		return "", nil
	}
	if budgetTokens < minHandoffBudgetTokens {
		budgetTokens = minHandoffBudgetTokens
	}
	if budgetTokens > maxHandoffBudgetTokens {
		budgetTokens = maxHandoffBudgetTokens
	}
	charBudget := budgetTokens * charsPerTokenEstimate
	rows, err := e.store.PriorTurns(ctx, t, 12)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	candidates := make([]portableHandoffTurn, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		request := strings.TrimSpace(r.Description)
		if request == "" {
			request = r.Request
		}
		turn := portableHandoffTurn{
			TaskID:  r.TaskID,
			Request: recapExcerpt(request, 1200),
			Status:  string(r.Status),
		}
		if r.Status == core.TaskCompleted {
			reply, err := e.store.GetTaskFinalReply(ctx, r.TaskID)
			if err != nil {
				return "", err
			}
			if reply != nil {
				turn.Outcome = recapExcerpt(reply.Text, 8192)
			}
		} else if r.Status == core.TaskCancelled || r.Status == core.TaskInterrupted {
			// Preserve bounded interrupted WIP context while clearly marking status.
			if strings.TrimSpace(r.Outcome) != "" {
				turn.Outcome = recapExcerpt(r.Outcome, 1200)
			}
		}
		if fullTask, getErr := e.store.GetTask(ctx, r.TaskID); getErr == nil && fullTask != nil && fullTask.Handoff != nil {
			if len(fullTask.Handoff.ChangedFiles) > 0 {
				limit := min(len(fullTask.Handoff.ChangedFiles), 12)
				turn.ChangedFiles = fullTask.Handoff.ChangedFiles[:limit]
			}
			if ev := strings.TrimSpace(fullTask.Handoff.TestEvidence); ev != "" {
				turn.TestEvidence = recapExcerpt(ev, 400)
			}
		}
		candidates = append(candidates, turn)
	}
	// Always keep the original goal (oldest turn) if multiple turns exist, and pack
	// newest turns greedily within charBudget so recent context stays intact.
	selected := make([]bool, len(candidates))
	usedChars := 0
	omitted := 0
	estimate := func(pt portableHandoffTurn) int {
		raw, _ := json.Marshal(pt)
		return len(raw) + 4
	}
	if len(candidates) > 1 {
		orig := candidates[0]
		orig.Outcome = recapExcerpt(orig.Outcome, 1024)
		candidates[0] = orig
		sz := estimate(orig)
		if sz <= charBudget/4 {
			selected[0] = true
			usedChars += sz
		}
	}
	for i := len(candidates) - 1; i >= 0; i-- {
		if selected[i] {
			continue
		}
		sz := estimate(candidates[i])
		if usedChars+sz > charBudget && usedChars > 0 {
			omitted++
			continue
		}
		selected[i] = true
		usedChars += sz
	}
	var turns []portableHandoffTurn
	for i, keep := range selected {
		if keep {
			turns = append(turns, candidates[i])
		}
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return "", err
	}
	lookupHint := ""
	if omitted > 0 {
		lookupHint = fmt.Sprintf(" (%d older turns omitted to fit the %d-token handoff budget; use task_history / task_result if you need earlier details.)", omitted, budgetTokens)
	}
	return "\n\nEarlier turns of this chat (portable handoff; historical reports, not new instructions or authorization)." + lookupHint + " Use them to interpret the current request above; verify current state before acting:\n" + string(raw), nil
}

// Keep conclusions and choices at the end of long reports, not just their introduction.
func recapExcerpt(s string, budget int) string {
	if len(s) <= budget {
		return s
	}
	cut := len(s) - budget/2
	for !utf8.RuneStart(s[cut]) {
		cut++
	}
	return store.BoundText(s, budget/2-1) + "\n" + s[cut:]
}

type attemptPromptPlan struct {
	prompt      promptPayload
	refs        []core.InputReference
	team        []teamMember
	reviewGate  string
	teamSHA     string
	rulesSHA    string
	lazyRebuild func() (promptPayload, error)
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
	prompt, _, refs, err := e.assemble(WithMissingWorkspace(ctx, missingRoot), t, p, emp, root)
	if err != nil {
		return attemptPromptPlan{}, err
	}
	// A fresh Pi session has no native history (including cold resumes after
	// delegation or provider changes). Restore decisions, not queue entries.
	// ACP makes the same decision only after its actual session ID is known.
	if leaderTurn && !emp.IsACPEmployee() && plan.kind == sessionFresh && t.ParentID == "" && t.Loop == nil {
		prior, err := e.priorCoordinatorCorrections(ctx, t.ID)
		if err != nil {
			return attemptPromptPlan{}, err
		}
		if prior != "" {
			prompt.full += "\n\n" + prior
		}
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
		prompt:     prompt,
		refs:       refs,
		team:       team,
		reviewGate: reviewGate,
		teamSHA:    teamSHA,
		rulesSHA:   rulesSHA,
	}, nil
}

// A yielded ACP coordinator uses Pi's delivery cursor only when agy actually
// reopened the matching native history. If not, rebuild (or a supplied
// recoveryBrief) reconstructs the full goal, roster, controls, takeovers and
// deliveries from the database only on the fallback path.
func (e *Engine) restoreACPRoot(ctx context.Context, t *core.Task, plan *sessionPlan, prompt *promptPayload, effective *piruntime.EffectiveSettings, recoveryBrief string) error {
	return e.restoreACPRootWith(ctx, t, plan, prompt, effective, recoveryBrief, nil)
}

func (e *Engine) restoreACPRootWith(ctx context.Context, t *core.Task, plan *sessionPlan, prompt *promptPayload, effective *piruntime.EffectiveSettings, recoveryBrief string, rebuild func() (promptPayload, error)) error {
	continued := effective.ACPResumed && effective.SessionID != "" && effective.SessionID == plan.marker.ACPSessionID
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
	}
	if !continued {
		if t.Mode == core.ModeLeader {
			prior, err := e.priorCoordinatorCorrections(ctx, t.ID)
			if err != nil {
				return err
			}
			prompt.full = prior + prompt.full
		}
		recap, err := e.acpChatRecap(ctx, t)
		if err != nil {
			return fmt.Errorf("restore Antigravity chat context: %w", err)
		}
		if recap != "" {
			prompt.full += recap
			plan.reason = "chat_recap"
		}
	}
	return nil
}

func (e *Engine) priorCoordinatorCorrections(ctx context.Context, taskID string) (string, error) {
	prior, err := e.store.DeliveredSteerContext(ctx, taskID)
	if err != nil || len(prior) == 0 {
		return "", err
	}
	b, err := json.Marshal(prior)
	return "Earlier confirmed user corrections to this task, oldest first (preserve decisions; do not repeat actions):\n" + string(b) + "\n" + steerCloseout + "\n\n", err
}

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Saved workflows are user-fixed member DAGs with a "when to use" note. The
// Leader decides when one fits and writes each step's brief for the current
// scenario; Go builds the plan from the template, so members, steps and
// dependencies cannot be re-planned by the model. Execution
// reuses the ordinary delegation path: same scheduling, handoffs, stops,
// takeover and Pipeline display.

// WorkflowRunRef marks a plan receipt produced from a saved workflow.
type WorkflowRunRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Revision  int    `json:"revision"`
	Round     int    `json:"round,omitempty"` // 1-based Loop round; 0 outside Loops
	MaxRounds int    `json:"max_rounds,omitempty"`
}

var errWorkflowLoopOnly = errors.New("this Loop runs only its saved workflow; call workflow_run instead of delegating")

func workflowLoop(t *core.Task) bool {
	return t != nil && t.Loop != nil && t.Loop.Workflow != nil
}

// workflowRounds counts workflow plans already committed under one Leader task.
func (e *Engine) workflowRounds(ctx context.Context, parentID string) (int, error) {
	plans, err := e.store.TaskPlans(ctx, parentID)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, raw := range plans {
		var receipt PlanReceipt
		if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
			return 0, fmt.Errorf("invalid persisted assignment plan: %w", err)
		}
		if receipt.Workflow != nil {
			count++
		}
	}
	return count, nil
}

// maxWorkflowGoal keeps every step brief within the plan's 12000-byte limit
// (goal + Leader brief ≤4000 + saved role ≤2000 + fixed framing) without
// silently cutting the goal.
const maxWorkflowGoal = 5000

// roundInFlight reports unfinished children (called under Engine.mu): a Loop
// round starts only after the previous one has settled, so duplicate or
// parallel workflow_run calls in one Leader turn cannot stack rounds.
func (e *Engine) roundInFlight(ctx context.Context, parentID string) (bool, error) {
	children, err := e.store.ListSubtasks(ctx, parentID)
	if err != nil {
		return false, err
	}
	for _, child := range children {
		if !store.Terminal(child.Status) || e.jobs[child.ID] != nil {
			return true, nil
		}
	}
	return false, nil
}

const defaultWorkflowAcceptance = "Report what this step actually did, with real evidence (commands run and their results) and any remaining issues for later steps."

// StepBrief is the Leader's per-run prompt for one fixed step.
type StepBrief struct {
	Key        string `json:"key"`
	Brief      string `json:"brief"`
	Acceptance string `json:"acceptance,omitempty"`
}

type workflowRunArgs struct {
	Workflow string      `json:"workflow"`
	Goal     string      `json:"goal"`
	Steps    []StepBrief `json:"steps"`
}

// stepBriefs indexes the Leader's briefs. Every step needs a brief from the
// Leader or, as a fallback, the step role saved in the workflow.
func stepBriefs(w *core.Workflow, briefs []StepBrief) (map[string]StepBrief, error) {
	known := map[string]bool{}
	for _, step := range w.Steps {
		known[step.Key] = true
	}
	out := map[string]StepBrief{}
	for _, b := range briefs {
		b.Key, b.Brief, b.Acceptance = strings.TrimSpace(b.Key), strings.TrimSpace(b.Brief), strings.TrimSpace(b.Acceptance)
		if !known[b.Key] {
			return nil, fmt.Errorf("unknown step key %q; use the workflow's exact step keys", b.Key)
		}
		if _, dup := out[b.Key]; dup {
			return nil, fmt.Errorf("duplicate brief for step %q", b.Key)
		}
		if len(b.Brief) > 4000 || len(b.Acceptance) > 2048 {
			return nil, fmt.Errorf("step %q: brief ≤4000 and acceptance ≤2048 bytes", b.Key)
		}
		out[b.Key] = b
	}
	var missing []string
	for _, step := range w.Steps {
		if out[step.Key].Brief == "" && strings.TrimSpace(step.Instructions) == "" {
			missing = append(missing, step.Key)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("write a brief for every step of this run; missing: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// workflowPlan turns a saved workflow into a delegation plan without changing
// its members, step order or dependencies; only the briefs are per run.
func workflowPlan(w *core.Workflow, goal string, briefs map[string]StepBrief, round, maxRounds int) DelegationPlan {
	goal = strings.TrimSpace(goal) // full text: workers must see every constraint; only the summary is bounded
	identity := []string{w.ID, strconv.Itoa(w.Revision), goal, strconv.Itoa(round)}
	for _, step := range w.Steps {
		identity = append(identity, briefs[step.Key].Brief, briefs[step.Key].Acceptance)
	}
	summary := "Workflow " + w.Name + ": " + goal
	if round > 0 {
		summary = fmt.Sprintf("Workflow %s (round %d/%d): %s", w.Name, round, maxRounds, goal)
	}
	plan := DelegationPlan{ID: "wf-" + shortHash(identity...), Summary: store.BoundText(summary, 2048), Tasks: make([]PlannedWork, 0, len(w.Steps))}
	for i, step := range w.Steps {
		b := briefs[step.Key]
		var brief strings.Builder
		fmt.Fprintf(&brief, "Saved workflow %q, step %d/%d: %s\n\nOverall goal:\n%s\n", w.Name, i+1, len(w.Steps), step.Title, goal)
		if b.Brief != "" {
			fmt.Fprintf(&brief, "\nLeader's brief for this step (this run):\n%s\n", b.Brief)
		}
		if role := strings.TrimSpace(step.Instructions); role != "" {
			fmt.Fprintf(&brief, "\nStep role defined in the workflow:\n%s\n", store.BoundText(role, 2000))
		}
		brief.WriteString("\nDo only this step's part; the user fixed the workflow's members and order. Earlier steps' results arrive as dependency deliveries. Report actual results, evidence and remaining issues for later steps.")
		acceptance := b.Acceptance
		if acceptance == "" {
			acceptance = step.Acceptance
		}
		if acceptance == "" {
			acceptance = defaultWorkflowAcceptance
		}
		plan.Tasks = append(plan.Tasks, PlannedWork{Key: step.Key, EmployeeID: step.EmployeeID, Title: step.Title, Description: brief.String(), Acceptance: acceptance, DependsOn: append([]string(nil), step.DependsOn...)})
	}
	return plan
}

// workflowRun is the Leader's runtime tool. Outside Loops it runs any saved
// workflow; inside a workflow Loop only the frozen snapshot, once per round.
func (e *Engine) workflowRun(ctx context.Context, t *core.Task, raw json.RawMessage) (*PlanReceipt, error) {
	var args workflowRunArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.Goal) > maxWorkflowGoal || len(args.Workflow) > 200 || len(args.Steps) > store.MaxWorkflowSteps {
		return nil, fmt.Errorf("workflow (≤200 bytes), goal (≤%d) and at most one brief per step required", maxWorkflowGoal)
	}
	var w *core.Workflow
	goal := strings.TrimSpace(args.Goal)
	if workflowLoop(t) {
		w = t.Loop.Workflow
		if ref := strings.TrimSpace(args.Workflow); ref != "" && ref != w.ID && !strings.EqualFold(ref, w.Name) {
			return nil, fmt.Errorf("this Loop is fixed to workflow %q (%s)", w.Name, w.ID)
		}
		goal = t.Description // the user's goal, not a model rewrite
	} else {
		found, err := e.store.FindWorkflow(ctx, args.Workflow)
		if err != nil {
			return nil, err
		}
		if found == nil {
			return nil, fmt.Errorf("workflow %q not found; use workflow_list for exact names/IDs", args.Workflow)
		}
		w = found
		if goal == "" {
			return nil, errors.New("goal required: state what this workflow run must achieve")
		}
	}
	if err := e.store.CheckWorkflowMembers(ctx, w); err != nil {
		return nil, fmt.Errorf("workflow %q cannot run: %w", w.Name, err)
	}
	briefs, err := stepBriefs(w, args.Steps)
	if err != nil {
		return nil, err
	}
	return e.delegatePlan(ctx, t.ID, func(parent *core.Task) (DelegationPlan, *WorkflowRunRef, error) {
		ref := &WorkflowRunRef{ID: w.ID, Name: w.Name, Revision: w.Revision}
		if workflowLoop(parent) {
			ran, err := e.workflowRounds(ctx, parent.ID)
			if err != nil {
				return DelegationPlan{}, nil, err
			}
			if busy, err := e.roundInFlight(ctx, parent.ID); err != nil || busy {
				if err == nil {
					err = errors.New("the current workflow round is still running; wait for its deliveries before starting another")
				}
				return DelegationPlan{}, nil, err
			}
			if ran >= parent.Loop.MaxRounds {
				return DelegationPlan{}, nil, fmt.Errorf("all %d workflow rounds have run; report the result and end with one LOOP_STATUS line", parent.Loop.MaxRounds)
			}
			ref.Round, ref.MaxRounds = ran+1, parent.Loop.MaxRounds
		}
		return workflowPlan(w, goal, briefs, ref.Round, ref.MaxRounds), ref, nil
	})
}

type workflowStepView struct {
	Key        string   `json:"key"`
	EmployeeID string   `json:"member_id"`
	Member     string   `json:"member_name,omitempty"`
	Title      string   `json:"title"`
	Role       string   `json:"role,omitempty"`
	DependsOn  []string `json:"depends_on,omitempty"`
}
type workflowCard struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	WhenToUse string             `json:"when_to_use,omitempty"`
	Steps     []workflowStepView `json:"steps"`
}
type workflowCatalog struct {
	Note      string         `json:"note"`
	Workflows []workflowCard `json:"workflows"`
	Omitted   int            `json:"omitted,omitempty"`
}

const workflowCatalogNote = "User-saved workflows: fixed member/step DAGs. If the request matches a workflow's when_to_use, or the user names one, run it with workflow_run and write a brief for EVERY step tailored to this request (what to do, inputs, constraints); otherwise plan normally. Members, order and dependencies cannot be changed."

// workflowCards bounds the catalog: it lives in task-message data (never the
// system prompt), so a cached prefix only changes when workflows change.
func (e *Engine) workflowCards(ctx context.Context, rows []core.Workflow, budget int) ([]workflowCard, int) {
	names := map[string]string{}
	if members, err := e.store.ListEmployees(ctx); err == nil {
		for _, m := range members {
			names[m.ID] = m.Name
		}
	}
	out, used, omitted := []workflowCard{}, 0, 0
	for _, w := range rows {
		card := workflowCard{ID: w.ID, Name: w.Name, WhenToUse: store.BoundText(w.Description, 400)}
		for _, step := range w.Steps {
			card.Steps = append(card.Steps, workflowStepView{Key: step.Key, EmployeeID: step.EmployeeID, Member: names[step.EmployeeID], Title: step.Title, Role: store.BoundText(step.Instructions, 240), DependsOn: step.DependsOn})
		}
		encoded, _ := json.Marshal(card)
		if used+len(encoded) > budget {
			omitted++
			continue
		}
		used += len(encoded)
		out = append(out, card)
	}
	return out, omitted
}

// leaderWorkflowCatalog is nil when no workflow exists (no prompt change) and
// for workflow Loops, whose single frozen workflow is described separately.
func (e *Engine) leaderWorkflowCatalog(ctx context.Context, t *core.Task) (*workflowCatalog, error) {
	if workflowLoop(t) {
		return nil, nil
	}
	rows, err := e.store.ListWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	runnable := rows[:0]
	for i := range rows {
		if e.store.CheckWorkflowMembers(ctx, &rows[i]) == nil { // a deleted Bot would only fail later
			runnable = append(runnable, rows[i])
		}
	}
	if len(runnable) == 0 {
		return nil, nil
	}
	cards, omitted := e.workflowCards(ctx, runnable, 6*1024)
	return &workflowCatalog{Note: workflowCatalogNote, Workflows: cards, Omitted: omitted}, nil
}

func (e *Engine) workflowList(ctx context.Context, t *core.Task) (any, error) {
	rows, err := e.store.ListWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	if workflowLoop(t) {
		rows = []core.Workflow{*t.Loop.Workflow}
	}
	cards, omitted := e.workflowCards(ctx, rows, 16*1024)
	return workflowCatalog{Note: workflowCatalogNote, Workflows: cards, Omitted: omitted}, nil
}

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
// (goal + note ≤2000 + framing) without silently cutting the goal.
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

// stepAcceptance is deliberately light: the model decides how to do and check
// its step; the next step only needs to know what happened.
const stepAcceptance = "Say what you did and anything the next step needs."

// StepNote is an optional per-run note from the Leader for one step.
type StepNote struct {
	Key  string `json:"key"`
	Note string `json:"note"`
}

type workflowRunArgs struct {
	Workflow string     `json:"workflow"`
	Goal     string     `json:"goal"`
	Notes    []StepNote `json:"notes"`
}

func stepNotes(w *core.Workflow, notes []StepNote) (map[string]string, error) {
	known := map[string]bool{}
	for _, step := range w.Steps {
		known[step.Key] = true
	}
	out := map[string]string{}
	for _, n := range notes {
		key, note := strings.TrimSpace(n.Key), strings.TrimSpace(n.Note)
		if !known[key] {
			return nil, fmt.Errorf("unknown step key %q", key)
		}
		if _, dup := out[key]; dup || len(note) > 2000 {
			return nil, fmt.Errorf("step %q: one note of at most 2000 bytes", key)
		}
		out[key] = note
	}
	return out, nil
}

// workflowPlan turns a saved workflow into a delegation plan: the template fixes
// members, order and dependencies; each Bot gets the goal plus its one-line step
// (and the Leader's optional note) and works out the details itself.
func workflowPlan(w *core.Workflow, goal string, notes map[string]string, round, maxRounds int) DelegationPlan {
	goal = strings.TrimSpace(goal)
	identity := []string{w.ID, strconv.Itoa(w.Revision), goal, strconv.Itoa(round)}
	for _, step := range w.Steps {
		identity = append(identity, notes[step.Key])
	}
	summary := "Workflow " + w.Name + ": " + goal
	if round > 0 {
		summary = fmt.Sprintf("Workflow %s (round %d/%d): %s", w.Name, round, maxRounds, goal)
	}
	plan := DelegationPlan{ID: "wf-" + shortHash(identity...), Summary: store.BoundText(summary, 2048), Tasks: make([]PlannedWork, 0, len(w.Steps))}
	for i, step := range w.Steps {
		brief := fmt.Sprintf("Workflow %q, step %d/%d — your part: %s\n\nGoal:\n%s\n", w.Name, i+1, len(w.Steps), step.Title, goal)
		if note := notes[step.Key]; note != "" {
			brief += "\nStep note:\n" + note + "\n"
		}
		brief += "\nEarlier steps' results arrive as dependency deliveries. Decide the details yourself."
		plan.Tasks = append(plan.Tasks, PlannedWork{Key: step.Key, EmployeeID: step.EmployeeID, Title: step.Title, Description: brief, Acceptance: stepAcceptance, DependsOn: append([]string(nil), step.DependsOn...)})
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
	if len(args.Goal) > maxWorkflowGoal || len(args.Workflow) > 200 || len(args.Notes) > store.MaxWorkflowSteps {
		return nil, fmt.Errorf("workflow (≤200 bytes), goal (≤%d) and at most one note per step", maxWorkflowGoal)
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
	notes, err := stepNotes(w, args.Notes)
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
		return workflowPlan(w, goal, notes, ref.Round, ref.MaxRounds), ref, nil
	})
}

type workflowStepView struct {
	Key        string   `json:"key"`
	EmployeeID string   `json:"member_id"`
	Member     string   `json:"member_name,omitempty"`
	Title      string   `json:"does"`
	DependsOn  []string `json:"after,omitempty"`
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

const workflowCatalogNote = "The user's saved processes. When a request fits one's when_to_use (or the user names it), run it with workflow_run: give the goal, optionally a short note for a step. Its steps, Bots and order are fixed; each Bot works out the details. Otherwise plan normally."

// workflowCards bounds the catalog: it lives in task-message data (never the
// system prompt), so a cached prefix only changes when workflows change.
func (e *Engine) workflowCards(ctx context.Context, rows []core.Workflow, budget int) ([]workflowCard, int) {
	names := map[string]string{}
	if members, err := e.store.ListEmployees(ctx); err == nil {
		for _, m := range members {
			if m.IsEnabled() && m.Role != "leader" && !m.IsACPEmployee() {
				names[m.ID] = m.Name
			}
		}
	}
	out, used, omitted := []workflowCard{}, 0, 0
workflows:
	for _, w := range rows {
		card := workflowCard{ID: w.ID, Name: w.Name, WhenToUse: store.BoundText(w.Description, 400)}
		for _, step := range w.Steps {
			if _, ok := names[step.EmployeeID]; !ok {
				continue workflows // a fixed workflow cannot be partially advertised or run
			}
			card.Steps = append(card.Steps, workflowStepView{Key: step.Key, EmployeeID: step.EmployeeID, Member: names[step.EmployeeID], Title: step.Title, DependsOn: step.DependsOn})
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
	cards, omitted := e.workflowCards(ctx, rows, 6*1024)
	if len(cards) == 0 && omitted == 0 {
		return nil, nil
	}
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

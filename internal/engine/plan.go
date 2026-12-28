package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type PlannedWork struct {
	Key               string   `json:"key"`
	EmployeeID        string   `json:"assigned_employee_id"`
	Title             string   `json:"title"`
	Description       string   `json:"description"`
	Acceptance        string   `json:"acceptance"`
	ReadOnly          bool     `json:"read_only,omitempty"`
	OwnedPaths        []string `json:"owned_paths,omitempty"` // Relative write scopes for concurrent conflict detection and pre-claims.
	DependsOn         []string `json:"depends_on,omitempty"`
	DependencyTaskIDs []string `json:"dependency_task_ids,omitempty"` // Completed siblings (or earlier completed turn deliverables in this conversation).

	Assessment *WorkAssessment `json:"assessment,omitempty"`
}
type DelegationPlan struct {
	ID            string        `json:"plan_id"`
	Summary       string        `json:"summary"`
	SharedContext string        `json:"shared_context,omitempty"` // Shared facts/contracts injected once into every task's cacheable prefix.
	Tasks         []PlannedWork `json:"tasks"`
	// Review asks the engine to append one read-only review gate after the plan. The
	// Leader decides per plan; small or trivial edits should not request it.
	Review      bool   `json:"review,omitempty"`
	ReviewScope string `json:"review_scope,omitempty"`
	ReviewerID  string `json:"reviewer_id,omitempty"` // Empty keeps the default gate choice.
}
type PlanNode struct {
	Key         string   `json:"key"`
	TaskID      string   `json:"task_id,omitempty"`
	Description string   `json:"description,omitempty"`
	External    []string `json:"dependency_task_ids,omitempty"`
	EmployeeID  string   `json:"assigned_employee_id"`
	Title       string   `json:"title"`
	Acceptance  string   `json:"acceptance"`
	OwnedPaths  []string `json:"owned_paths,omitempty"`
	DependsOn   []string `json:"depends_on,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	ReviewScope string   `json:"review_scope,omitempty"`
	ReadOnly    bool     `json:"read_only,omitempty"`

	Assessment *WorkAssessment `json:"assessment,omitempty"`

	Level string `json:"member_level,omitempty"`
}
type PlanReceipt struct {
	ID            string     `json:"plan_id"`
	Summary       string     `json:"summary"`
	SharedContext string     `json:"shared_context,omitempty"`
	Hash          string     `json:"request_hash"`
	Tasks         []PlanNode `json:"tasks"`
	// Workflow is set only for plans built verbatim from a saved workflow.
	Workflow *WorkflowRunRef `json:"workflow,omitempty"`
}

func orderPlan(plan DelegationPlan) ([]PlannedWork, error) {
	if strings.TrimSpace(plan.ID) == "" || len(plan.ID) > 128 || strings.TrimSpace(plan.Summary) == "" || len(plan.Summary) > 2048 || len(plan.Tasks) < 1 || len(plan.Tasks) > 8 {
		return nil, errors.New("plan_id, summary and 1–8 bounded tasks required")
	}
	if len(plan.SharedContext) > maxBatchSharedContext {
		return nil, fmt.Errorf("shared_context must be at most %d bytes", maxBatchSharedContext)
	}
	if plan.ReviewScope != "" && (!plan.Review || plan.ReviewScope != "changes" && plan.ReviewScope != "content") {
		return nil, errors.New("review_scope requires review=true and changes or content")
	}
	if plan.ReviewerID != "" && (!plan.Review || len(plan.ReviewerID) > 128) {
		return nil, errors.New("reviewer_id requires review=true and an exact reviewer ID")
	}
	nodes := map[string]PlannedWork{}
	for _, task := range plan.Tasks {
		if task.Key == "" || len(task.Key) > 64 || strings.TrimSpace(task.EmployeeID) == "" || strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Description) == "" || strings.TrimSpace(task.Acceptance) == "" || len(task.Title) > 512 || len(task.Description) > 12000 || len(task.Acceptance) > 2048 || len(task.DependsOn) > 8 {
			return nil, errors.New("each task needs key, exact member ID, title, bounded brief and acceptance criteria")
		}
		if len(task.DependencyTaskIDs) > 16 {
			return nil, errors.New("at most 16 earlier task dependencies per item")
		}
		if task.ReadOnly && len(task.OwnedPaths) > 0 {
			return nil, fmt.Errorf("task %s: read_only task cannot declare owned_paths", task.Key)
		}
		normalizedPaths, err := normalizeOwnedPaths(task.OwnedPaths)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", task.Key, err)
		}
		task.OwnedPaths = normalizedPaths
		if err := task.Assessment.validate(); err != nil {
			return nil, fmt.Errorf("task %s: %w", task.Key, err)
		}
		if err := validateReadOnly(task.ReadOnly, task.Assessment); err != nil {
			return nil, fmt.Errorf("task %s: %w", task.Key, err)
		}
		if _, ok := nodes[task.Key]; ok {
			return nil, errors.New("duplicate task key")
		}
		nodes[task.Key] = task
	}
	ordered := []PlannedWork{}
	state := map[string]int{}
	var visit func(string) error
	visit = func(key string) error {
		task, ok := nodes[key]
		if !ok {
			return fmt.Errorf("unknown dependency key %q", key)
		}
		if state[key] == 1 {
			return errors.New("cyclic task dependencies")
		}
		if state[key] == 2 {
			return nil
		}
		state[key] = 1
		seen := map[string]bool{}
		for _, dep := range task.DependsOn {
			if seen[dep] {
				return errors.New("duplicate dependency")
			}
			seen[dep] = true
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[key] = 2
		ordered = append(ordered, task)
		return nil
	}
	for _, task := range plan.Tasks {
		if err := visit(task.Key); err != nil {
			return nil, err
		}
	}
	if err := validateConcurrentOwnedPaths(ordered); err != nil {
		return nil, err
	}
	return ordered, nil
}
func (e *Engine) DelegatePlan(ctx context.Context, parentID string, plan DelegationPlan) (*PlanReceipt, error) {
	return e.delegatePlan(ctx, parentID, func(parent *core.Task) (DelegationPlan, *WorkflowRunRef, error) {
		if workflowLoop(parent) {
			return DelegationPlan{}, nil, errWorkflowLoopOnly
		}
		return plan, nil, nil
	})
}

// delegatePlan commits one plan for a live Leader. build runs under Engine.mu
// after the parent is verified, so workflow round budgets cannot race.
func (e *Engine) delegatePlan(ctx context.Context, parentID string, build func(*core.Task) (DelegationPlan, *WorkflowRunRef, error)) (*PlanReceipt, error) {
	submittedAt := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.delegatePlanLocked(ctx, parentID, build, nil, submittedAt)
}
func (e *Engine) delegatePlanLocked(ctx context.Context, parentID string, build func(*core.Task) (DelegationPlan, *WorkflowRunRef, error), approval *activation, submittedAt time.Time) (*PlanReceipt, error) {
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parent, err := e.store.GetTask(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		return nil, errors.New("parent task not found")
	}
	if e.fencedLocked(parent.ProjectID, parent.ConversationID) {
		return nil, ErrProjectStopping
	}
	parentJob := e.jobs[parentID]
	if approval != nil {
		parentJob = approval.parent
	}
	marker, marked := ctx.Value(planningKey{}).(planningRun)
	if marked && (parentJob == nil || parentJob.planning != marker.revision || parentJob.runID != marker.run || parentID != marker.root) {
		return nil, store.ErrPlanRevision
	}
	if parentJob == nil || parentJob.ctx.Err() != nil || store.Terminal(parent.Status) {
		return nil, errors.New("only the active coordinator can submit a plan")
	}
	plan, workflow, err := build(parent)
	if err != nil {
		return nil, err
	}
	proposal := parentJob.planning > 0
	if proposal && (!marked || workflow != nil) {
		return nil, errPlanMode
	}
	if proposal {
		if marker.proof == nil {
			return nil, store.ErrPlanReadonly
		}
		select {
		case <-marker.proof.ready:
		default:
			return nil, store.ErrPlanReadonly
		}
	}
	if parent.Control.UserInterrupted || parent.Control.DispatchPaused {
		return nil, errors.New("dispatch paused by user interruption; summarize existing outcomes only; user must explicitly continue as a new request")
	}
	run, revision, scope := parentJob.runID, parentJob.planning, scopeOf(parentJob.ctx)
	phase, settled := parentJob.phase, parentJob.childrenSettled
	var prepared *preparedDispatch
	if workflow == nil && !proposal && approval == nil {
		e.mu.Unlock()
		func() {
			defer e.mu.Lock()
			prepared, err = e.prepareDispatch(ctx, parent, plan, workflow, scope, false)
		}()
	} else {
		prepared, err = e.prepareDispatch(ctx, parent, plan, workflow, scope, proposal)
	}
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if e.closed {
		return nil, ErrClosed
	}
	if e.fencedLocked(parent.ProjectID, parent.ConversationID) {
		return nil, ErrProjectStopping
	}
	if e.jobs[parentID] != parentJob || parentJob.ctx.Err() != nil || parentJob.runID != run || parentJob.planning != revision || scopeOf(parentJob.ctx) != scope ||
		parentJob.phase != phase || parentJob.childrenSettled != settled || parentJob.questionsClosed {
		return nil, store.ErrPlanStale
	}
	snap, ordered, receipt := prepared.snapshot, prepared.ordered, prepared.receipt
	tasks, members, acpGrants := prepared.tasks, prepared.members, prepared.grants
	project, encoded := &snap.Project, prepared.encoded
	if prepared.existing != "" {
		return e.replayDispatchLocked(ctx, parentID, prepared.existing, receipt.Hash, prepared.assessments, proposal || approval != nil)
	}
	seen := map[string]bool{}
	for i, work := range ordered {
		if work.Assessment == nil || work.Assessment.Escalates == "" {
			continue
		}
		handoff, err := e.assessmentHandoff(ctx, parent, members[work.EmployeeID], work.Assessment, seen)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", work.Key, err)
		}
		if !proposal {
			tasks[i].InputHandoff = handoff
		}
	}
	if proposal || approval != nil {
		directory := marker.directory
		if approval != nil {
			directory = approval.directory
		} else if err := checkPlanReceiptSize(receipt); err != nil {
			return nil, err
		}
		preview, binding, err := e.planEvidence(ctx, parentID, receipt, ordered, directory)
		if err != nil {
			return nil, err
		}
		if proposal {
			if err = e.store.Propose(ctx, parentID, parentJob.runID, plan.ID, string(encoded), preview, binding, parentJob.planning); err != nil {
				return nil, err
			}
			select {
			case parentJob.yield <- struct{}{}:
			default:
			}
			return receipt, nil
		}
		if preview != string(approval.draft.Preview) || binding != approval.draft.Binding {
			return nil, store.ErrPlanStale
		}
	}
	payload, _ := json.Marshal(receipt)
	if approval != nil {
		return e.activatePlan(ctx, approval, project, parent, tasks, members, acpGrants, receipt, string(payload), submittedAt)
	}
	existing, err := e.store.CommitDispatch(ctx, snap, tasks, string(payload))
	if err != nil {
		return nil, err
	}
	if existing != "" {
		return e.replayDispatchLocked(ctx, parentID, existing, receipt.Hash, prepared.assessments, false)
	}
	jobs := make([]*job, 0, len(tasks))
	childCtx := parentJob.ctx
	if workflow == nil {
		childCtx = e.dispatchContext(parentJob, parent)
	}
	for _, task := range tasks {
		child := e.newJobLocked(acpChildContext(childCtx, task, acpGrants[task.ID]), task)
		child.submittedAt = submittedAt
		child.admitted = members[task.AssignedEmployeeID]
		if parentJob.approved && !child.admitted.IsACPEmployee() {
			child.timings = &phaseClock{}
			child.barrier = parentJob.barrier
		}
		jobs = append(jobs, child)
	}
	select {
	case parentJob.yield <- struct{}{}:
	default:
	}
	for _, child := range jobs {
		go e.run(child)
	}
	return receipt, nil
}

// Keep the existing plan-ID replay contract. An exact duplicate under a new
// key is not a new assignment. Never infer equivalence from role/title alone,
// silently drop a DAG node, or prevent a fresh check after a plan settles.
func rejectRepeatedDispatch(plans []string, plan DelegationPlan, ordered []PlannedWork, children []core.Task) error {
	seen := map[string]string{}
	for _, work := range ordered {
		key := work.Key
		work.Key = ""
		data, err := json.Marshal(work)
		if err != nil {
			return err
		}
		if first, ok := seen[string(data)]; ok {
			return fmt.Errorf("tasks %q and %q duplicate the same assignment; use one owner and reference that step, or specify the different scope", first, key)
		}
		seen[string(data)] = key
	}
	active := map[string]bool{}
	for _, child := range children {
		if !store.Terminal(child.Status) {
			active[child.ID] = true
		}
	}
	if len(active) == 0 {
		return nil
	}
	for _, raw := range plans {
		var prior PlanReceipt
		if json.Unmarshal([]byte(raw), &prior) != nil || prior.Workflow != nil {
			continue
		}
		for _, step := range prior.Tasks {
			if !active[step.TaskID] {
				continue
			}
			plan.ID = prior.ID
			data, err := json.Marshal(plan)
			if err != nil {
				return err
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) == prior.Hash {
				return fmt.Errorf("identical plan %q is still active (task %s); wait for its delivery instead of dispatching again", prior.ID, step.TaskID)
			}
			break
		}
	}
	return nil
}

const reviewGateKey = "review_gate"
const reviewSkippedPrefix = "[Review skipped]"

// reviewGateTask appends a reviewer node that waits for every implementation task.
// Dependencies are direct so the reviewer receives each delivery's changed files.
func reviewGateTask(parent *core.Task, reviewerID string, plan DelegationPlan, tasks []*core.Task, nodes []PlanNode) (*core.Task, PlanNode) {
	node := reviewGateNode(reviewerID, plan, nodes)
	deps := make([]string, 0, len(tasks))
	for _, task := range tasks {
		deps = append(deps, task.ID)
	}
	title, acceptance := node.Title, node.Acceptance
	id := core.NewID("task")
	task := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: reviewerID, Title: title, Description: scopedReviewBrief(node.ReviewScope) + "\n\nPlan summary: " + store.BoundText(plan.Summary, 2048) + "\n\nAcceptance criteria:\n" + acceptance, DependencyTaskIDs: deps, Mode: core.ModeDirect, Status: core.TaskPending, Kind: core.TaskKindReview, ReadOnly: true}
	node.TaskID = id
	return task, node
}
func reviewGateNode(reviewerID string, plan DelegationPlan, nodes []PlanNode) PlanNode {
	key := reviewGateKey
	for used := true; used; {
		used = false
		for _, node := range nodes {
			if node.Key == key {
				key += "_"
				used = true
			}
		}
	}
	keys := make([]string, 0, len(nodes))
	for _, node := range nodes {
		keys = append(keys, node.Key)
	}
	acceptance := "First line is APPROVE or CHANGES_REQUESTED; every finding cites path:line with a concrete fix."
	title := "Review · " + store.BoundText(plan.Summary, 200)
	return PlanNode{Key: key, EmployeeID: reviewerID, Title: title, Acceptance: acceptance, DependsOn: keys, ReviewScope: plan.ReviewScope, Kind: core.TaskKindReview, ReadOnly: true}
}

// reviewHasWork reports whether any completed dependency produced observable changes.
// Shell activity counts conservatively because its file effects are not tracked.
func reviewHasWork(deps []*core.Task) bool {
	for _, dep := range deps {
		if dep.Handoff == nil || !strings.HasPrefix(dep.Handoff.TestEvidence, "Engine observed no successful write/edit tool calls.") {
			return true // no engine observation available: review rather than guess
		}
		if len(dep.Handoff.ChangedFiles) > 0 || strings.Contains(dep.Handoff.TestEvidence, shellUntrackedMarker) || strings.Contains(dep.Handoff.TestEvidence, incompleteObservationNote) {
			return true
		}
	}
	return false
}

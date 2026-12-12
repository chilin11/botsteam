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
	Review     bool   `json:"review,omitempty"`
	ReviewerID string `json:"reviewer_id,omitempty"` // Empty keeps the default gate choice.
}
type PlanNode struct {
	Key        string   `json:"key"`
	TaskID     string   `json:"task_id"`
	EmployeeID string   `json:"assigned_employee_id"`
	Title      string   `json:"title"`
	Acceptance string   `json:"acceptance"`
	OwnedPaths []string `json:"owned_paths,omitempty"`
	DependsOn  []string `json:"depends_on,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	ReadOnly   bool     `json:"read_only,omitempty"`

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
	e.mu.Lock()
	defer e.mu.Unlock()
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
	if parentJob == nil || parentJob.ctx.Err() != nil || store.Terminal(parent.Status) {
		return nil, errors.New("only the active coordinator can submit a plan")
	}
	project, err := e.store.GetProject(ctx, parent.ProjectID)
	if err != nil {
		return nil, err
	}
	leader, err := e.store.GetEmployee(ctx, parent.AssignedEmployeeID)
	if err != nil {
		return nil, err
	}
	if project == nil || leader == nil || leader.Role != "leader" || parent.Mode != core.ModeLeader || project.LeaderEmployeeID != leader.ID {
		return nil, errors.New("delegation requires the configured coordinator in team mode")
	}
	plan, workflow, err := build(parent)
	if err != nil {
		return nil, err
	}
	ordered, err := orderPlan(plan)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(plan)
	if workflow != nil {
		encoded, _ = json.Marshal(struct {
			Plan     DelegationPlan  `json:"plan"`
			Workflow *WorkflowRunRef `json:"workflow"`
		}{plan, workflow})
	}
	digest := sha256.Sum256(encoded)
	hash := fmt.Sprintf("%x", digest[:])
	assessments := make([]*WorkAssessment, 0, len(ordered)+1)
	for _, work := range ordered {
		assessments = append(assessments, work.Assessment)
	}
	if plan.Review {
		assessments = append(assessments, nil)
	}
	if err := e.dispatchAllowed(ctx, parentID, assessments...); err != nil {
		return nil, err
	}
	existing, err := e.store.TaskPlan(ctx, parentID, plan.ID)
	if err != nil {
		return nil, err
	}
	if existing != "" {
		var receipt PlanReceipt
		if json.Unmarshal([]byte(existing), &receipt) != nil {
			return nil, errors.New("invalid stored plan")
		}
		if receipt.Hash != hash {
			return nil, errors.New("plan_id already exists with different work; choose a new ID for a revised plan")
		}
		for i := range receipt.Tasks {
			if receipt.Tasks[i].Kind == core.TaskKindReview {
				receipt.Tasks[i].ReadOnly = true
			}
		}
		return &receipt, nil
	}
	children, err := e.store.ListSubtasks(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if len(children)+len(ordered) > 32 {
		return nil, errors.New("task delegation budget exceeded (32 children)")
	}
	completed := make(map[string]bool, len(children))
	for _, child := range children {
		if child.Status == core.TaskCompleted && child.ProjectID == parent.ProjectID {
			completed[child.ID] = true
		}
	}
	receipt := &PlanReceipt{ID: plan.ID, Summary: plan.Summary, SharedContext: strings.TrimSpace(plan.SharedContext), Hash: hash, Tasks: []PlanNode{}, Workflow: workflow}
	ids := map[string]string{}
	tasks := make([]*core.Task, 0, len(ordered)+1)
	members := make(map[string]*core.Employee)
	acpGrants := make(map[string]bool) // keyed by task, not Bot: assessments can differ
	hasReviewer := false
	seenEscalations := map[string]bool{}
	for _, work := range ordered {
		target, err := e.delegationEmployeeFor(ctx, parent, parentJob, work.EmployeeID, workflow != nil, work.Assessment, work.ReadOnly)
		if err != nil {
			return nil, err
		}
		emp := target.Employee
		members[emp.ID] = emp
		if emp.Role == "leader" || emp.ID == leader.ID {
			return nil, errors.New("plan targets must be worker members; recursive delegation is disabled")
		}
		hasReviewer = hasReviewer || (emp.Role == "reviewer" && emp.ID == work.EmployeeID)
		handoff, err := e.assessmentHandoff(ctx, parent, emp, work.Assessment, seenEscalations)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", work.Key, err)
		}
		id := core.NewID("task")
		ids[work.Key] = id
		acpGrants[id] = target.allowACP
		dependencies := make([]string, 0, len(work.DependencyTaskIDs)+len(work.DependsOn))
		for _, source := range work.DependencyTaskIDs {
			if !completed[source] {
				ok, depErr := e.isEarlierCompletedConversationDeliverable(ctx, parent, source)
				if depErr != nil {
					return nil, depErr
				}
				if !ok {
					return nil, fmt.Errorf("task %s: dependency_task_ids must name completed siblings under this parent or completed deliverables from an earlier settled turn in this conversation", work.Key)
				}
			}
			dependencies = append(dependencies, source)
		}
		for _, dep := range work.DependsOn {
			dependencies = append(dependencies, ids[dep])
		}
		tasks = append(tasks, &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parentID, AssignedEmployeeID: emp.ID, Title: work.Title, Description: work.Description + "\n\nAcceptance criteria:\n" + work.Acceptance, DependencyTaskIDs: dependencies, InputHandoff: handoff, Mode: core.ModeDirect, Status: core.TaskPending, ReadOnly: work.ReadOnly})
		receipt.Tasks = append(receipt.Tasks, PlanNode{Key: work.Key, TaskID: id, EmployeeID: emp.ID, Title: work.Title, Acceptance: work.Acceptance, OwnedPaths: work.OwnedPaths, DependsOn: work.DependsOn, ReadOnly: work.ReadOnly, Assessment: work.Assessment, Level: emp.TaskLevel})
	}
	if hasReviewer && plan.ReviewerID != "" {
		return nil, errors.New("use reviewer_id for the review gate, not alongside an ordinary reviewer task")
	}
	if plan.Review && !hasReviewer {
		if len(children)+len(tasks) >= 32 {
			return nil, errors.New("requested review exceeds the task delegation budget (32 children)")
		}
		rows, err := e.store.ListEmployees(ctx)
		if err != nil {
			return nil, err
		}
		routes := e.routesFor(ctx, parent, project)
		routes.acp = routes.acp && workflow == nil && scopeOf(parentJob.ctx).leads(parent)
		reviewer := routes.selectGateMember(rows, plan.ReviewerID)
		if reviewer == nil || reviewer.ID == leader.ID {
			return nil, errors.New("requested review needs an eligible reviewer: use team_list for an enabled reviewer with review capability; never silently replace an explicit choice")
		}
		if reviewer.IsACPEmployee() && !routes.remote {
			return nil, ErrLocalACPReviewUnsupported
		}
		members[reviewer.ID] = reviewer
		task, node := reviewGateTask(parent, reviewer.ID, plan, tasks, receipt.Tasks)
		if reviewer.IsACPEmployee() {
			acpGrants[task.ID] = true
		}
		tasks = append(tasks, task)
		receipt.Tasks = append(receipt.Tasks, node)
	}
	payload, _ := json.Marshal(receipt)
	if err = e.store.CreateDispatchTasks(ctx, tasks, string(payload)); err != nil {
		return nil, err
	}
	jobs := make([]*job, 0, len(tasks))
	for _, task := range tasks {
		child := e.newJobLocked(acpChildContext(parentJob.ctx, task, acpGrants[task.ID]), task)
		child.admitted = members[task.AssignedEmployeeID]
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

const reviewGateKey = "review_gate"
const reviewSkippedPrefix = "[Review skipped]"

// reviewGateTask appends a reviewer node that waits for every implementation task.
// Dependencies are direct so the reviewer receives each delivery's changed files.
func reviewGateTask(parent *core.Task, reviewerID string, plan DelegationPlan, tasks []*core.Task, nodes []PlanNode) (*core.Task, PlanNode) {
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
	deps, keys := make([]string, 0, len(tasks)), make([]string, 0, len(nodes))
	for i, task := range tasks {
		deps = append(deps, task.ID)
		keys = append(keys, nodes[i].Key)
	}
	acceptance := "First line is APPROVE or CHANGES_REQUESTED; every finding cites path:line with a concrete fix."
	title := "Review · " + store.BoundText(plan.Summary, 200)
	id := core.NewID("task")
	task := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: reviewerID, Title: title, Description: reviewGateBrief + "\n\nPlan summary: " + store.BoundText(plan.Summary, 2048) + "\n\nAcceptance criteria:\n" + acceptance, DependencyTaskIDs: deps, Mode: core.ModeDirect, Status: core.TaskPending, Kind: core.TaskKindReview, ReadOnly: true}
	return task, PlanNode{Key: key, TaskID: id, EmployeeID: reviewerID, Title: title, Acceptance: acceptance, DependsOn: keys, Kind: core.TaskKindReview, ReadOnly: true}
}

// reviewHasWork reports whether any completed dependency produced observable changes.
// Shell activity counts conservatively because its file effects are not tracked.
func reviewHasWork(deps []*core.Task) bool {
	for _, dep := range deps {
		if dep.Handoff == nil || !strings.HasPrefix(dep.Handoff.TestEvidence, "Engine observed") {
			return true // no engine observation available: review rather than guess
		}
		if len(dep.Handoff.ChangedFiles) > 0 || strings.Contains(dep.Handoff.TestEvidence, shellUntrackedMarker) {
			return true
		}
	}
	return false
}

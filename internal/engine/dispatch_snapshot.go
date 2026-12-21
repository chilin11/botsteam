package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type preparedDispatch struct {
	snapshot    *store.DispatchSnapshot
	ordered     []PlannedWork
	receipt     *PlanReceipt
	existing    string
	assessments []*WorkAssessment
	tasks       []*core.Task
	members     map[string]*core.Employee
	grants      map[string]bool
	encoded     []byte
}

func (e *Engine) replayDispatchLocked(ctx context.Context, parentID, existing, hash string, assessments []*WorkAssessment, reserved bool) (*PlanReceipt, error) {
	if err := e.dispatchAllowed(ctx, parentID, assessments...); err != nil {
		return nil, err
	}
	if reserved {
		return nil, store.ErrPlanRevision
	}
	var receipt PlanReceipt
	if json.Unmarshal([]byte(existing), &receipt) != nil {
		return nil, errors.New("invalid stored plan")
	}
	if receipt.Hash != hash {
		return nil, fmt.Errorf("%w: plan_id already exists with different work; choose a new ID for a revised plan", store.ErrPlanConflict)
	}
	for i := range receipt.Tasks {
		if receipt.Tasks[i].Kind == core.TaskKindReview {
			receipt.Tasks[i].ReadOnly = true
		}
	}
	return &receipt, nil
}

func (e *Engine) prepareDispatch(ctx context.Context, parent *core.Task, plan DelegationPlan, workflow *WorkflowRunRef, scope acpScope, proposal bool) (*preparedDispatch, error) {
	parentID := parent.ID
	// validate normalizes escalation placeholders; concurrent replays may share the request.
	plan.Tasks = slices.Clone(plan.Tasks)
	for i, w := range plan.Tasks {
		if w.Assessment != nil {
			a := *w.Assessment
			plan.Tasks[i].Assessment = &a
		}
	}
	ordered, err := orderPlan(plan)
	if err != nil {
		return nil, err
	}
	if proposal {
		plan.Tasks = ordered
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
	var deps []string
	seenDeps := map[string]bool{}
	for _, w := range ordered {
		for _, id := range w.DependencyTaskIDs {
			if !seenDeps[id] {
				deps = append(deps, id)
				seenDeps[id] = true
			}
		}
	}
	snap, err := e.store.ReadDispatchSnapshot(ctx, parent, deps)
	if err != nil {
		return nil, err
	}
	children, rows, project := snap.Children, snap.Employees, &snap.Project
	roster := make(map[string]*core.Employee, len(rows))
	for i := range rows {
		roster[rows[i].ID] = &rows[i]
	}
	leader := roster[parent.AssignedEmployeeID]
	if leader == nil || leader.Role != "leader" || parent.Mode != core.ModeLeader || project.LeaderEmployeeID != leader.ID {
		return nil, errors.New("delegation requires the configured coordinator in team mode")
	}
	existing, err := store.FindTaskPlan(snap.Plans, plan.ID)
	if err != nil {
		return nil, err
	}
	if existing != "" {
		return &preparedDispatch{snapshot: snap, receipt: &PlanReceipt{Hash: hash}, existing: existing, assessments: assessments}, nil
	}
	if !workflowLoop(parent) && len(leaderTakeoverCandidates(children, parent.Control)) > 0 {
		for _, a := range assessments {
			if a == nil || a.Escalates == "" {
				return nil, errLeaderTakeoverRequired
			}
		}
	}
	routes := e.routesFor(ctx, parent, project)
	routes.acp = routes.acp && workflow == nil && scope.leads(parent)
	workerRoutes := routes
	if workflow != nil {
		workerRoutes = delegationRoutes{}
	}
	if workflow == nil {
		if err := rejectRepeatedDispatch(snap.Plans, plan, ordered, children); err != nil {
			return nil, err
		}
	}
	if len(children)+len(ordered) > 32 {
		return nil, errors.New("task delegation budget exceeded (32 children)")
	}
	receipt := &PlanReceipt{ID: plan.ID, Summary: plan.Summary, SharedContext: strings.TrimSpace(plan.SharedContext), Hash: hash, Tasks: []PlanNode{}, Workflow: workflow}
	ids := map[string]string{}
	tasks := make([]*core.Task, 0, len(ordered)+1)
	members := make(map[string]*core.Employee)
	acpGrants := make(map[string]bool) // keyed by task, not Bot: assessments can differ
	hasReviewer := false
	checked := map[string]memberRoute{}

	for _, work := range ordered {
		member := roster[work.EmployeeID]
		if member == nil {
			return nil, fmt.Errorf("Bot %q not found; use an exact member ID", work.EmployeeID)
		}
		if snap.Execution.BindingID != "" && (member.IsACPEmployee() || core.IsACPProvider(member.FallbackProviderID)) {
			return nil, store.ErrIsolationACP
		}
		route, ok := checked[member.ID]
		if !ok {
			route, err = workerRoutes.memberRoute(member)
			if err != nil {
				return nil, err
			}
			checked[member.ID] = route
		}
		target, err := route.target(work.Assessment, work.ReadOnly)
		if err != nil {
			return nil, err
		}
		emp := target.Employee
		members[emp.ID] = emp
		if emp.Role == "leader" || emp.ID == leader.ID {
			return nil, errors.New("plan targets must be worker members; recursive delegation is disabled")
		}
		hasReviewer = hasReviewer || (emp.Role == "reviewer" && emp.ID == work.EmployeeID)
		id := ""
		if !proposal {
			id = core.NewID("task")
		}
		ids[work.Key] = id
		acpGrants[id] = target.allowACP
		dependencies := make([]string, 0, len(work.DependencyTaskIDs)+len(work.DependsOn))
		dependencies = append(dependencies, work.DependencyTaskIDs...)
		for _, dep := range work.DependsOn {
			dependencies = append(dependencies, ids[dep])
		}
		if !proposal {
			tasks = append(tasks, &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parentID, AssignedEmployeeID: emp.ID, Title: work.Title, Description: work.Description + "\n\nAcceptance criteria:\n" + work.Acceptance, DependencyTaskIDs: dependencies, Mode: core.ModeDirect, Status: core.TaskPending, ReadOnly: work.ReadOnly})
		}
		receipt.Tasks = append(receipt.Tasks, PlanNode{Key: work.Key, TaskID: id, EmployeeID: emp.ID, Title: work.Title, Acceptance: work.Acceptance, OwnedPaths: work.OwnedPaths, DependsOn: work.DependsOn, ReadOnly: work.ReadOnly, Assessment: work.Assessment, Level: emp.TaskLevel})
	}
	if hasReviewer && plan.ReviewerID != "" {
		return nil, errors.New("use reviewer_id for the review gate, not alongside an ordinary reviewer task")
	}
	if plan.Review && !hasReviewer {
		if len(children)+len(ordered) >= 32 {
			return nil, errors.New("requested review exceeds the task delegation budget (32 children)")
		}
		reviewer := routes.selectGateMember(rows, plan.ReviewerID)
		if reviewer == nil || reviewer.ID == leader.ID {
			return nil, errors.New("requested review needs an eligible reviewer: use team_list for an enabled reviewer with review capability; never silently replace an explicit choice")
		}
		if reviewer.IsACPEmployee() && !routes.remote {
			return nil, ErrLocalACPReviewUnsupported
		}
		if snap.Execution.BindingID != "" && (reviewer.IsACPEmployee() || core.IsACPProvider(reviewer.FallbackProviderID)) {
			return nil, store.ErrIsolationACP
		}
		members[reviewer.ID] = reviewer
		node := reviewGateNode(reviewer.ID, plan, receipt.Tasks)
		if !proposal {
			task, _ := reviewGateTask(parent, reviewer.ID, plan, tasks, receipt.Tasks)
			node.TaskID = task.ID
			if reviewer.IsACPEmployee() {
				acpGrants[task.ID] = true
			}
			tasks = append(tasks, task)
		}
		receipt.Tasks = append(receipt.Tasks, node)
	}
	return &preparedDispatch{snapshot: snap, ordered: ordered, receipt: receipt, assessments: assessments, tasks: tasks, members: members, grants: acpGrants, encoded: encoded}, nil
}

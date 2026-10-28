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
	Key         string   `json:"key"`
	EmployeeID  string   `json:"assigned_employee_id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Acceptance  string   `json:"acceptance"`
	DependsOn   []string `json:"depends_on,omitempty"`
}
type DelegationPlan struct {
	ID      string        `json:"plan_id"`
	Summary string        `json:"summary"`
	Tasks   []PlannedWork `json:"tasks"`
}
type PlanNode struct {
	Key        string   `json:"key"`
	TaskID     string   `json:"task_id"`
	EmployeeID string   `json:"assigned_employee_id"`
	Title      string   `json:"title"`
	Acceptance string   `json:"acceptance"`
	DependsOn  []string `json:"depends_on,omitempty"`
}
type PlanReceipt struct {
	ID      string     `json:"plan_id"`
	Summary string     `json:"summary"`
	Hash    string     `json:"request_hash"`
	Tasks   []PlanNode `json:"tasks"`
}

func orderPlan(plan DelegationPlan) ([]PlannedWork, error) {
	if strings.TrimSpace(plan.ID) == "" || len(plan.ID) > 128 || strings.TrimSpace(plan.Summary) == "" || len(plan.Summary) > 2048 || len(plan.Tasks) < 1 || len(plan.Tasks) > 8 {
		return nil, errors.New("plan_id, summary and 1–8 bounded tasks required")
	}
	nodes := map[string]PlannedWork{}
	for _, task := range plan.Tasks {
		if task.Key == "" || len(task.Key) > 64 || strings.TrimSpace(task.EmployeeID) == "" || strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Description) == "" || strings.TrimSpace(task.Acceptance) == "" || len(task.Title) > 512 || len(task.Description) > 12000 || len(task.Acceptance) > 2048 || len(task.DependsOn) > 8 {
			return nil, errors.New("each task needs key, exact member ID, title, bounded brief and acceptance criteria")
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
	return ordered, nil
}
func (e *Engine) DelegatePlan(ctx context.Context, parentID string, plan DelegationPlan) (*PlanReceipt, error) {
	ordered, err := orderPlan(plan)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(plan)
	digest := sha256.Sum256(encoded)
	hash := fmt.Sprintf("%x", digest[:])
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	parent, err := e.store.GetTask(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		return nil, errors.New("parent task not found")
	}
	if e.stopping[parent.ProjectID] {
		return nil, ErrProjectStopping
	}
	parentJob := e.jobs[parentID]
	if parentJob == nil || parentJob.ctx.Err() != nil || store.Terminal(parent.Status) {
		return nil, errors.New("only a live Leader task may submit a plan")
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
		return nil, errors.New("only the configured project Leader in team mode may plan delegation")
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
		return &receipt, nil
	}
	if err := e.dispatchAllowed(ctx, parentID); err != nil {
		return nil, err
	}
	children, err := e.store.ListSubtasks(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if len(children)+len(ordered) > 32 {
		return nil, errors.New("Leader task delegation budget exceeded (32 children)")
	}
	receipt := &PlanReceipt{ID: plan.ID, Summary: plan.Summary, Hash: hash, Tasks: []PlanNode{}}
	ids := map[string]string{}
	tasks := make([]*core.Task, 0, len(ordered))
	for _, work := range ordered {
		emp, err := e.store.GetEmployee(ctx, work.EmployeeID)
		if err != nil {
			return nil, err
		}
		if emp == nil {
			return nil, fmt.Errorf("member %q not found; use team_list exact IDs", work.EmployeeID)
		}
		if emp.Role == "leader" || emp.ID == leader.ID {
			return nil, errors.New("plan targets must be worker members; recursive delegation is disabled")
		}
		id := core.NewID("task")
		ids[work.Key] = id
		dependencies := []string{}
		for _, dep := range work.DependsOn {
			dependencies = append(dependencies, ids[dep])
		}
		tasks = append(tasks, &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parentID, AssignedEmployeeID: emp.ID, Title: work.Title, Description: work.Description + "\n\nAcceptance criteria:\n" + work.Acceptance, DependencyTaskIDs: dependencies, Mode: core.ModeDirect, Status: core.TaskPending})
		receipt.Tasks = append(receipt.Tasks, PlanNode{work.Key, id, emp.ID, work.Title, work.Acceptance, work.DependsOn})
	}
	payload, _ := json.Marshal(receipt)
	if err = e.store.CreateTaskPlan(ctx, tasks, string(payload)); err != nil {
		return nil, err
	}
	jobs := make([]*job, 0, len(tasks))
	for _, task := range tasks {
		jobs = append(jobs, e.newJobLocked(parentJob.ctx, task))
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

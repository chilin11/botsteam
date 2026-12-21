package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *Store) CreateTask(ctx context.Context, t *core.Task) error {
	return s.createTasks(ctx, []*core.Task{t}, "", false)
}

// CreateTaskPlan commits all children and the visible plan together, or none.
// Children must be topologically ordered: dependencies are prior siblings.
func (s *Store) CreateTaskPlan(ctx context.Context, tasks []*core.Task, payload string) error {
	if err := validateTaskPlan(tasks, payload); err != nil {
		return err
	}
	return s.createTasks(ctx, tasks, payload, false)
}

// CreateDispatchTasks is the live engine path. Recheck the roster in the same
// transaction as task/receipt creation; raw CreateTask remains usable for history.
func (s *Store) CreateDispatchTasks(ctx context.Context, tasks []*core.Task, payload string) error {
	if payload != "" {
		if err := validateTaskPlan(tasks, payload); err != nil {
			return err
		}
	} else if len(tasks) != 1 || tasks[0] == nil {
		return errors.New("a single task or a delegation plan is required")
	}
	return s.createTasks(ctx, tasks, payload, true)
}

const MaxTaskPlanBytes = 64 * 1024

func validateTaskPlan(tasks []*core.Task, payload string) error {
	if len(tasks) == 0 || len(tasks) > 9 || tasks[0] == nil || tasks[0].ParentID == "" || payload == "" || len(payload) > MaxTaskPlanBytes || !json.Valid([]byte(payload)) {
		return errors.New("bounded delegation plan required")
	}
	if len(tasks) == 9 && (tasks[8] == nil || tasks[8].Kind != core.TaskKindReview) {
		return errors.New("ninth plan task must be the engine review gate")
	}
	for _, task := range tasks {
		if task == nil || task.ParentID != tasks[0].ParentID || task.ProjectID != tasks[0].ProjectID {
			return errors.New("plan children must share one project and parent")
		}
	}
	return nil
}
func (s *Store) createTasks(ctx context.Context, tasks []*core.Task, payload string, dispatch bool) error {
	return s.createTasksWithExecution(ctx, tasks, payload, dispatch, core.ExecutionRef{})
}

func (s *Store) createTasksWithExecution(ctx context.Context, tasks []*core.Task, payload string, dispatch bool, ref core.ExecutionRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertTasksTx(ctx, tx, tasks, payload, dispatch, ref); err != nil {
		return err
	}
	if payload == "" {
		return tx.Commit()
	}
	return s.commitEvents(ctx, tx, tasks[0].ID, tasks[0].ParentID)
}
func insertTasksTx(ctx context.Context, tx *sql.Tx, tasks []*core.Task, payload string, dispatch bool, ref core.ExecutionRef) error {
	var err error
	if dispatch && tasks[0].ParentID != "" {
		if err := checkDispatchOwner(ctx, tx, tasks[0].ParentID, tasks[0].ProjectID); err != nil {
			return err
		}
	}
	for _, task := range tasks {
		if dispatch {
			if err := checkTaskTarget(ctx, tx, task); err != nil {
				return err
			}
		}
		if err = insertPendingTask(ctx, tx, task, false); err != nil {
			return err
		}
		if ref.BindingID != "" {
			var actual core.ExecutionRef
			if err = tx.QueryRowContext(ctx, `SELECT binding_id,generation,selection_revision,project_binding_revision FROM task_execution WHERE task_id=?`, task.ID).Scan(&actual.BindingID, &actual.Generation, &actual.SelectionRevision, &actual.ProjectBindingRevision); err != nil || actual != ref {
				return ErrExecutionTask
			}
		}
	}
	if payload != "" {
		now := time.Now().UTC()
		for _, task := range tasks {
			if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?, '', 'task_created', ?, ?)`, task.ID, task.Title, now); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?, '', 'team_plan', ?, ?)`, tasks[0].ParentID, payload, now); err != nil {
			return err
		}
	}
	return nil
}

var ErrModelNotConfigured = errors.New("configure and enable a model in Settings before starting this Bot")
var ErrEmployeeDisabled = errors.New("Bot is disabled; enable it before starting new work")

func CheckDispatchEmployee(emp *core.Employee) error {
	if emp == nil {
		return errors.New("Bot not found")
	}
	if emp.Disabled {
		return fmt.Errorf("%s: %w", emp.ID, ErrEmployeeDisabled)
	}
	if !emp.HasConfiguredModel() {
		return fmt.Errorf("%s: %w", emp.ID, ErrModelNotConfigured)
	}
	return nil
}

func dispatchEmployee(ctx context.Context, q rowQuerier, id string) (*core.Employee, error) {
	emp := &core.Employee{ID: id}
	err := q.QueryRowContext(ctx, `SELECT role,provider_id,model_id,disabled,dispatch_focus FROM employees WHERE id=?`, id).Scan(&emp.Role, &emp.ProviderID, &emp.ModelID, &emp.Disabled, &emp.DispatchFocus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("Bot %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	return emp, CheckDispatchEmployee(emp)
}

func checkDispatchOwner(ctx context.Context, q rowQuerier, taskID, projectID string) error {
	var id string
	if err := q.QueryRowContext(ctx, `SELECT assigned_employee_id FROM tasks WHERE id=? AND project_id=?`, taskID, projectID).Scan(&id); err != nil {
		return err
	}
	_, err := dispatchEmployee(ctx, q, id)
	return err
}

func checkTaskTarget(ctx context.Context, q rowQuerier, task *core.Task) error {
	if task == nil {
		return errors.New("task required")
	}
	var workflow *core.Workflow
	if task.Loop != nil {
		workflow = task.Loop.Workflow
	}
	return checkExecutionTarget(ctx, q, task.ProjectID, task.Mode, task.AssignedEmployeeID, workflow)
}

func checkExecutionTarget(ctx context.Context, q rowQuerier, projectID string, mode core.ExecutionMode, id string, workflow *core.Workflow) error {
	emp, err := dispatchEmployee(ctx, q, id)
	if err != nil {
		return err
	}
	if mode == core.ModeLeader {
		var leader string
		if err := q.QueryRowContext(ctx, `SELECT leader_employee_id FROM projects WHERE id=?`, projectID).Scan(&leader); err != nil {
			return err
		}
		if leader != id || emp.Role != "leader" {
			return errors.New("team mode requires the project's configured coordinator")
		}
	}
	if workflow != nil {
		return checkMembers(ctx, q, workflow)
	}
	return nil
}

// scheduled is set only by StartLoopIteration, never inferred from caller-supplied IDs.
func insertPendingTask(ctx context.Context, tx *sql.Tx, t *core.Task, scheduled bool) error {
	if t == nil || t.ID == "" || t.ProjectID == "" || t.AssignedEmployeeID == "" || strings.TrimSpace(t.Title) == "" {
		return errors.New("task id, project, employee and title required")
	}
	if t.Mode != core.ModeDirect && t.Mode != core.ModeLeader {
		return errors.New("invalid execution mode")
	}
	if t.Channel == "" {
		t.Channel = core.ChannelProject
	}
	if t.Channel != core.ChannelProject && t.Channel != core.ChannelDirect {
		return errors.New("invalid conversation channel")
	}
	if t.Channel == core.ChannelDirect && (t.Mode != core.ModeDirect || t.ParentID != "") {
		return errors.New("direct conversations require a root direct task")
	}
	if t.Status == "" {
		t.Status = core.TaskPending
	}
	if t.Status != core.TaskPending {
		return errors.New("new task must be pending")
	}
	if len(t.Title) > 4096 || len(t.Description) > 256*1024 || len(t.DependencyTaskIDs) > 64 {
		return errors.New("task input exceeds limit")
	}
	if t.InputHandoff != nil {
		if err := validateHandoff(t.InputHandoff); err != nil {
			return err
		}
	}
	var project core.Project
	project.ID = t.ProjectID
	var restoring bool
	if err := tx.QueryRowContext(ctx, `SELECT root_path,mode,default_employee_id,EXISTS(SELECT 1 FROM restore_operations o WHERE o.project_id=projects.id AND o.state IN ('preparing','prepared','applying','needs_reconciliation')) FROM projects WHERE id=?`, t.ProjectID).Scan(&project.RootPath, &project.Mode, &project.DefaultEmployeeID, &restoring); err != nil {
		return err
	}
	if restoring {
		return errors.New("workspace restore in progress or requires reconciliation")
	}
	if core.IsDirectorylessProject(&project) && !directorylessTaskTx(ctx, tx, t, &project) {
		return errors.New("directoryless chat requires its selected Bot in the direct channel and direct mode")
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM employees WHERE id=?`, t.AssignedEmployeeID).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return errors.New("assigned employee not found")
	}
	if err := prepareTaskAttachmentsTx(ctx, tx, t); err != nil {
		return err
	}
	if t.ParentID != "" {
		var project, conversation string
		var status core.TaskStatus
		if err := tx.QueryRowContext(ctx, `SELECT project_id,status,conversation_id FROM tasks WHERE id=?`, t.ParentID).Scan(&project, &status, &conversation); err != nil {
			return fmt.Errorf("parent: %w", err)
		}
		if project != t.ProjectID || (status != core.TaskRunning && status != core.TaskPending) {
			return errors.New("parent must be running or pending in same project")
		}
		t.ConversationID = conversation // members always belong to the Leader's conversation
	} else if t.Channel == core.ChannelDirect {
		t.ConversationID = ""
	} else if err := bindConversationTx(ctx, tx, t); err != nil {
		return err
	}
	if err := ValidateForkTaskTx(ctx, tx, t); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range t.DependencyTaskIDs {
		if seen[id] || id == t.ID {
			return errors.New("invalid duplicate/self dependency")
		}
		seen[id] = true
		var project, parent, conv, status string
		var depCreated time.Time
		if err := tx.QueryRowContext(ctx, `SELECT project_id,parent_id,conversation_id,status,created_at FROM tasks WHERE id=?`, id).Scan(&project, &parent, &conv, &status, &depCreated); err != nil {
			return fmt.Errorf("dependency: %w", err)
		}
		if project != t.ProjectID || t.ParentID == "" {
			return errors.New("dependencies must be existing siblings in same project")
		}
		if parent == t.ParentID {
			continue
		}
		// Also permit completed deliverables from a strictly earlier, already-settled
		// turn in the exact same conversation (e.g., prior-turn Architect/UX handoffs).
		if status != string(core.TaskCompleted) || t.ConversationID == "" || conv != t.ConversationID || id == t.ParentID {
			return errors.New("dependencies must be existing siblings in same project")
		}
		var currentParentCreated time.Time
		if err := tx.QueryRowContext(ctx, `SELECT created_at FROM tasks WHERE id=?`, t.ParentID).Scan(&currentParentCreated); err != nil {
			return errors.New("dependencies must be existing siblings in same project")
		}
		if parent == "" {
			if !depCreated.Before(currentParentCreated) {
				return errors.New("dependencies must be existing siblings in same project")
			}
			continue
		}
		var depParentStatus, depParentConv, depParentProj string
		var depParentCreated time.Time
		if err := tx.QueryRowContext(ctx, `SELECT project_id,conversation_id,status,created_at FROM tasks WHERE id=?`, parent).Scan(&depParentProj, &depParentConv, &depParentStatus, &depParentCreated); err != nil {
			return errors.New("dependencies must be existing siblings in same project")
		}
		if depParentProj != t.ProjectID || depParentConv != t.ConversationID || depParentStatus != string(core.TaskCompleted) || !depParentCreated.Before(currentParentCreated) {
			return errors.New("dependencies must be existing siblings in same project")
		}
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	t.InputVersion = 1
	input, err := json.Marshal(t.InputHandoff)
	if err != nil {
		return err
	}
	deps, _ := json.Marshal(t.DependencyTaskIDs)
	readOnly := 0
	if t.ReadOnly {
		readOnly = 1
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tasks (`+taskColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.ParentID, t.Title, t.Description, t.AssignedEmployeeID, t.Mode, t.Status, t.ResultSummary, t.ResultCommitSHA, t.CreatedAt, t.UpdatedAt, string(input), t.InputVersion, string(deps), t.Channel, t.Kind, t.ConversationID, readOnly, t.Persist)
	if err != nil {
		return err
	}
	if err = bindTaskAttachmentsTx(ctx, tx, t); err != nil {
		return err
	}
	if err = freezeConversationModelTx(ctx, tx, t); err != nil {
		return err
	}
	if t.PlanFirst {
		if err = beginPlan(ctx, tx, t); err != nil {
			return err
		}
	}
	if err = freezeCurrentExecution(ctx, tx, t); err != nil {
		return err
	}
	if t.Loop != nil {
		// A single-Bot Loop runs in direct mode; a workflow Loop is a Leader team
		// turn that runs its frozen workflow snapshot each round.
		wantMode := core.ModeDirect
		snapshot := ""
		if t.Loop.Workflow != nil {
			wantMode = core.ModeLeader
			if err := ValidateWorkflow(t.Loop.Workflow); err != nil {
				return err
			}
			raw, err := json.Marshal(t.Loop.Workflow)
			if err != nil {
				return err
			}
			snapshot = string(raw)
		}
		if t.ParentID != "" || t.Mode != wantMode || !scheduled && strings.TrimSpace(t.Loop.Criteria) == "" || len(t.Loop.Criteria) > 4096 || t.Loop.MaxRounds < 1 {
			return errors.New("loop requires a root task in the matching mode, criteria and positive rounds")
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_loops(task_id,criteria,max_rounds) VALUES(?,?,?)`, t.ID, t.Loop.Criteria, t.Loop.MaxRounds); err != nil {
			return err
		}
		if snapshot != "" {
			if _, err = tx.ExecContext(ctx, `INSERT INTO task_loop_workflows(task_id,workflow_json) VALUES(?,?)`, t.ID, snapshot); err != nil {
				return err
			}
		}
	}
	return freezeTaskWorkspaceTx(ctx, tx, t)
}

// TaskPlans returns the durable plan receipts for one Leader turn, in commit order.
func (s *Store) TaskPlans(ctx context.Context, parentID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return taskPlans(ctx, s.db, parentID)
}

type rowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func taskPlans(ctx context.Context, q rowsQuerier, parentID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT payload FROM events WHERE task_id=? AND type='team_plan' ORDER BY id`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		plans = append(plans, raw)
	}
	return plans, rows.Err()
}

func (s *Store) TaskPlan(ctx context.Context, parentID, planID string) (string, error) {
	plans, err := s.TaskPlans(ctx, parentID)
	if err != nil {
		return "", err
	}
	return FindTaskPlan(plans, planID)
}
func FindTaskPlan(plans []string, planID string) (string, error) {
	for _, raw := range plans {
		var p struct {
			ID string `json:"plan_id"`
		}
		if json.Unmarshal([]byte(raw), &p) != nil {
			return "", errors.New("invalid persisted plan")
		}
		if p.ID == planID {
			return raw, nil
		}
	}
	return "", nil
}

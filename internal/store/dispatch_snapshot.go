package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type DispatchSnapshot struct {
	Project   core.Project
	Employees []core.Employee
	Children  []core.Task
	Plans     []string
	Execution core.ExecutionRef
	root      string
	binding   PlanBinding
	state     string
	deps      []string
}

// The read transaction ends before routing (which may consult external account policy).
func (s *Store) ReadDispatchSnapshot(ctx context.Context, parent *core.Task, deps []string) (*DispatchSnapshot, error) {
	if parent == nil || parent.Control == nil {
		return nil, ErrPlanStale
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	d := &DispatchSnapshot{root: parent.ID, deps: deps, binding: PlanBinding{Members: map[string]string{}, Dependencies: map[string]string{}}}
	b := &d.binding
	if err = readPlanRoot(ctx, tx, parent.ID, b); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPlanStale
	} else if err != nil {
		return nil, err
	}
	if b.Project != parent.ProjectID || b.Conversation != parent.ConversationID || b.Leader != parent.AssignedEmployeeID || parent.Control.Revision != b.Control {
		return nil, ErrPlanStale
	}
	if len(deps) > 0 {
		_, err = dependencyStates(ctx, tx, &core.Task{ParentID: parent.ID, ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, Channel: parent.Channel, DependencyTaskIDs: deps})
		if err != nil {
			return nil, err
		}
	}
	if err = readPlanDependencies(ctx, tx, b, deps); err != nil {
		return nil, err
	}
	d.Project = core.Project{ID: b.Project, RootPath: b.Root, LeaderEmployeeID: b.Leader}
	if d.Project.Workspace, err = decodeWorkspace(b.Workspace); err != nil {
		return nil, err
	}
	if d.Plans, err = taskPlans(ctx, tx, d.root); err != nil {
		return nil, err
	}
	if d.state, err = dispatchState(ctx, tx, d.root, d); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+employeeColumns+` FROM employees ORDER BY role = 'leader' DESC,
 CASE id WHEN 'bot_leader' THEN 0 WHEN 'bot_architect' THEN 1 WHEN 'bot_designer' THEN 2 WHEN 'bot_frontend' THEN 3
 WHEN 'bot_backend_senior' THEN 4 WHEN 'bot_tester' THEN 5 WHEN 'bot_reviewer' THEN 6 WHEN 'bot_researcher' THEN 7 ELSE 8 END,created_at ASC,name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, err
		}
		d.Employees = append(d.Employees, *emp)
		b.Members[emp.ID] = planMemberDigest(emp)
	}
	return d, rows.Err()
}

// A policy edit need not bump binding_revision. Include the effective policy,
// takeover inputs and the append-only receipt cursor in the commit check.
func dispatchState(ctx context.Context, tx *sql.Tx, root string, load *DispatchSnapshot) (string, error) {
	var p core.Project
	var ref core.ExecutionRef
	var policy string
	var cursor int64
	err := tx.QueryRowContext(ctx, `SELECT p.mode,p.default_employee_id,p.settings_json,p.updated_at,
 coalesce(json_array(pp.root,pp.capabilities,pp.explicit),''),coalesce(x.binding_id,''),coalesce(x.generation,0),coalesce(x.selection_revision,0),coalesce(x.project_binding_revision,0),
 coalesce((SELECT max(id) FROM events WHERE task_id=t.id AND type='team_plan'),0)
 FROM tasks t JOIN projects p ON p.id=t.project_id LEFT JOIN project_permissions pp ON pp.project_id=p.id LEFT JOIN task_execution x ON x.task_id=t.id WHERE t.id=?`, root).Scan(&p.Mode, &p.DefaultEmployeeID, &p.SettingsJSON, &p.UpdatedAt, &policy, &ref.BindingID, &ref.Generation, &ref.SelectionRevision, &ref.ProjectBindingRevision, &cursor)
	if err != nil {
		return "", err
	}
	if load != nil {
		load.Project.Mode = p.Mode
		load.Project.DefaultEmployeeID = p.DefaultEmployeeID
		load.Project.SettingsJSON = p.SettingsJSON
		load.Execution = ref
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.status,t.kind,t.assigned_employee_id,t.dependency_ids_json,
 CASE WHEN t.status='failed' THEN t.result_summary ELSE '' END,coalesce(c.revision,0),coalesce(c.user_interrupted,0),coalesce(c.dispatch_paused,0),coalesce(c.blocked_by,''),coalesce(c.replacement_task_id,''),coalesce(h.revision,0),t.input_version
 FROM tasks t LEFT JOIN task_controls c ON c.task_id=t.id LEFT JOIN handoffs h ON h.task_id=t.id WHERE t.parent_id=? ORDER BY t.id`, root)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	versions := []any{p.Mode, p.DefaultEmployeeID, p.SettingsJSON, p.UpdatedAt, policy, ref, cursor}
	for rows.Next() {
		var child core.Task
		var c core.TaskControl
		var deps string
		var revision int
		if err = rows.Scan(&child.ID, &child.Status, &child.Kind, &child.AssignedEmployeeID, &deps, &child.ResultSummary, &c.Revision, &c.UserInterrupted, &c.DispatchPaused, &c.BlockedBy, &c.ReplacementID, &revision, &child.InputVersion); err != nil {
			return "", err
		}
		versions = append(versions, child.ID, child.Status, child.Kind, child.AssignedEmployeeID, deps, c, revision, child.InputVersion, child.ResultSummary)
		if load != nil {
			child.ParentID = root
			child.ProjectID = load.Project.ID
			child.Control = &c
			if err = json.Unmarshal([]byte(deps), &child.DependencyTaskIDs); err != nil {
				return "", err
			}
			load.Children = append(load.Children, child)
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(versions)
	return PlanHash(string(raw)), err
}

// CommitDispatch returns an existing receipt instead of re-starting jobs on a concurrent replay.
func (s *Store) CommitDispatch(ctx context.Context, d *DispatchSnapshot, tasks []*core.Task, payload string) (string, error) {
	if err := validateTaskPlan(tasks, payload); err != nil {
		return "", err
	}
	if d == nil || tasks[0].ParentID != d.root || tasks[0].ProjectID != d.binding.Project {
		return "", ErrPlanStale
	}
	type identity struct {
		ID   string `json:"plan_id"`
		Hash string `json:"request_hash"`
	}
	var plan identity
	if json.Unmarshal([]byte(payload), &plan) != nil || plan.ID == "" || plan.Hash == "" {
		return "", ErrPlanInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	b := d.binding
	b.Members = map[string]string{b.Leader: d.binding.Members[b.Leader]}
	var ids []string
	for _, t := range tasks {
		if _, ok := b.Members[t.AssignedEmployeeID]; !ok {
			ids = append(ids, t.AssignedEmployeeID)
			b.Members[t.AssignedEmployeeID] = d.binding.Members[t.AssignedEmployeeID]
		}
	}
	expected, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	actual, err := planBinding(ctx, tx, d.root, ids, d.deps, PlanDirectory{})
	if err != nil || actual != string(expected) {
		return "", ErrPlanStale
	}
	state, err := dispatchState(ctx, tx, d.root, nil)
	if err != nil {
		return "", err
	}
	plans := d.Plans
	if state != d.state {
		plans, err = taskPlans(ctx, tx, d.root)
		if err != nil {
			return "", err
		}
	}
	prior, err := FindTaskPlan(plans, plan.ID)
	if err != nil {
		return "", err
	}
	if prior != "" {
		var old identity
		if json.Unmarshal([]byte(prior), &old) != nil || old.Hash != plan.Hash {
			return "", fmt.Errorf("%w: plan_id already exists with different work; choose a new ID for a revised plan", ErrPlanConflict)
		}
		return prior, nil
	}
	if state != d.state {
		return "", ErrPlanStale
	}
	if err = insertTasksTx(ctx, tx, tasks, payload, true, d.Execution); err != nil {
		return "", err
	}
	return "", s.commitEvents(ctx, tx, tasks[0].ID, d.root)
}

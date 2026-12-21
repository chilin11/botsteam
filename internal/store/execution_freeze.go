package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"errors"
	"time"
)

// CreateExecutionTasks freezes the explicit managed selection in the same
// transaction as the model snapshot, attachment links and any delegation plan.
func (s *Store) CreateExecutionTasks(ctx context.Context, tasks []*core.Task, payload string, ref core.ExecutionRef) error {
	if ref.BindingID == "" {
		return s.CreateDispatchTasks(ctx, tasks, payload)
	}
	if payload != "" {
		if err := validateTaskPlan(tasks, payload); err != nil {
			return err
		}
	} else if len(tasks) != 1 || tasks[0] == nil {
		return errors.New("a single task or a delegation plan is required")
	}
	return s.createTasksWithExecution(ctx, tasks, payload, true, ref)
}
func freezeExecutionTask(ctx context.Context, tx *sql.Tx, t *core.Task, ref core.ExecutionRef) error {
	if ref.BindingID == "" {
		return nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO task_execution(task_id,root_task_id,binding_id,generation,selection_revision,project_binding_revision)
 SELECT t.id,CASE WHEN t.parent_id='' THEN t.id ELSE parent.root_task_id END,b.id,b.generation,c.revision,b.project_binding_revision
 FROM tasks t JOIN conversation_execution c ON c.project_id=t.project_id AND c.conversation_id=t.conversation_id
 JOIN execution_bindings b ON b.id=c.binding_id AND b.generation=c.generation AND b.conversation_id=t.conversation_id AND b.project_id=t.project_id
 LEFT JOIN task_execution parent ON parent.task_id=t.parent_id
 WHERE t.id=? AND c.mode='managed_worktree' AND c.revision=? AND b.id=? AND b.generation=? AND b.project_binding_revision=?
 AND b.project_binding_revision=coalesce((SELECT binding_revision FROM project_permissions WHERE project_id=b.project_id),0)
 AND (b.state IN ('ready','retained') OR (b.state='leased' AND b.lease_purpose='execute' AND b.lease_expires_at>unixepoch('subsec')*1000))
 AND NOT EXISTS(SELECT 1 FROM execution_operations o WHERE o.binding_id=b.id AND o.state IN ('preparing','applying','needs_reconciliation'))
 AND (t.parent_id='' OR (parent.binding_id=b.id AND parent.generation=b.generation AND parent.selection_revision=c.revision AND parent.project_binding_revision=b.project_binding_revision))`, t.ID, ref.SelectionRevision, ref.BindingID, ref.Generation, ref.ProjectBindingRevision)
	return executionOne(res, err, ErrExecutionTask)
}
func (s *Store) TaskExecution(ctx context.Context, taskID string) (core.ExecutionRef, error) {
	var ref core.ExecutionRef
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(x.binding_id,''),coalesce(x.generation,0),coalesce(x.selection_revision,0),coalesce(x.project_binding_revision,0) FROM tasks t LEFT JOIN task_execution x ON x.task_id=t.id WHERE t.id=?`, taskID).Scan(&ref.BindingID, &ref.Generation, &ref.SelectionRevision, &ref.ProjectBindingRevision)
	return ref, err
}
func (s *Store) CreateExecutionRun(ctx context.Context, run *core.Run, b core.ExecutionBinding) error {
	if b.ID == "" {
		return s.CreateRun(ctx, run)
	}
	if b.LeasePurpose != "execute" {
		return ErrExecutionLease
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertRun(ctx, tx, run); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO run_execution(run_id,task_id,binding_id,generation,lease_epoch,started_at)
 SELECT ?,t.id,x.binding_id,x.generation,?,? FROM task_execution x JOIN tasks t ON t.id=x.task_id
 JOIN conversation_execution c ON c.conversation_id=t.conversation_id AND c.project_id=t.project_id AND c.binding_id=x.binding_id AND c.generation=x.generation AND c.revision=x.selection_revision
 WHERE x.task_id=? AND t.status IN ('pending','running') AND t.assigned_employee_id=? AND EXISTS(SELECT 1 FROM execution_bindings WHERE `+leaseCurrent+` AND id=x.binding_id AND generation=x.generation AND project_binding_revision=x.project_binding_revision AND project_id=t.project_id AND conversation_id=t.conversation_id)`, run.ID, b.LeaseEpoch, run.StartedAt.UnixMilli(), run.TaskID, run.EmployeeID, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	return tx.Commit()
}

type ExecutionHolder struct {
	RunID, TaskID, BindingID string
	Generation, LeaseEpoch   int64
	Released                 bool
}

func (s *Store) RunExecution(ctx context.Context, runID string) (ExecutionHolder, error) {
	var h ExecutionHolder
	err := s.db.QueryRowContext(ctx, `SELECT r.id,r.task_id,coalesce(x.binding_id,''),coalesce(x.generation,0),coalesce(x.lease_epoch,0),x.released_at IS NOT NULL FROM runs r LEFT JOIN run_execution x ON r.id=x.run_id LEFT JOIN task_execution t ON t.task_id=r.task_id WHERE r.id=? AND (t.binding_id IS NULL OR x.binding_id=t.binding_id)`, runID).Scan(&h.RunID, &h.TaskID, &h.BindingID, &h.Generation, &h.LeaseEpoch, &h.Released)
	return h, err
}
func (s *Store) ActiveExecutionRuns(ctx context.Context, id string) ([]ExecutionHolder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id,task_id,binding_id,generation,lease_epoch FROM run_execution WHERE binding_id=? AND released_at IS NULL ORDER BY started_at,run_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var holders []ExecutionHolder
	for rows.Next() {
		var h ExecutionHolder
		if err = rows.Scan(&h.RunID, &h.TaskID, &h.BindingID, &h.Generation, &h.LeaseEpoch); err != nil {
			return nil, err
		}
		holders = append(holders, h)
	}
	return holders, rows.Err()
}

// Only after the supervisor confirmed cleanup. A quarantined owner may record
// cleanup during reconciliation, but may not publish with an expired epoch.
func (s *Store) ReleaseExecutionRun(ctx context.Context, runID string, b core.ExecutionBinding) error {
	res, err := s.db.ExecContext(ctx, `UPDATE run_execution SET released_at=? WHERE run_id=? AND binding_id=? AND generation=? AND lease_epoch=? AND released_at IS NULL AND EXISTS(SELECT 1 FROM execution_bindings WHERE `+bindingCAS+` AND state IN ('leased','quarantined') AND lease_purpose='execute')`, time.Now().UnixMilli(), runID, b.ID, b.Generation, b.LeaseEpoch, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner)
	return executionOne(res, err, ErrExecutionLease)
}

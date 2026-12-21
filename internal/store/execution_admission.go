package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"errors"
)

var (
	ErrIsolationACP    = errors.New("acp_isolation_unsupported")
	ErrIsolationRemote = errors.New("remote_isolation_unsupported")
	ErrExecutionClosed = errors.New("workspace_removed")
	ErrExecutionBroker = errors.New("managed_broker_unavailable")
)

type ExecutionExpectation struct {
	Mode              string `json:"mode"`
	BindingID         string `json:"binding_id"`
	Generation        int64  `json:"generation"`
	SelectionRevision int64  `json:"selection_revision"`
}
type executionAdmission struct {
	expected    *ExecutionExpectation
	denyManaged bool
}
type executionAdmissionKey struct{}

func WithExecutionAdmission(ctx context.Context, expected *ExecutionExpectation, denyManaged bool) context.Context {
	return context.WithValue(ctx, executionAdmissionKey{}, executionAdmission{expected, denyManaged})
}

func checkExecutionModel(ctx context.Context, q rowQuerier, id, task string, override *core.ModelSelection) error {
	var provider, fallback string
	err := q.QueryRowContext(ctx, `SELECT coalesce(json_extract(m.selection_json,'$.provider_id'),e.provider_id),e.fallback_provider_id FROM employees e LEFT JOIN task_model_snapshots m ON m.task_id=? WHERE e.id=?`, task, id).Scan(&provider, &fallback)
	if err != nil {
		return err
	}
	if override != nil {
		provider = override.ProviderID
	}
	if core.IsACPProvider(provider) || core.IsACPProvider(fallback) {
		return ErrIsolationACP
	}
	return nil
}
func freezeCurrentExecution(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	gate, _ := ctx.Value(executionAdmissionKey{}).(executionAdmission)
	if t.ConversationID == "" {
		if gate.expected != nil && gate.expected.Mode != "shared" {
			return ErrExecutionSelection
		}
		return nil
	}
	var mode, raw string
	var ref core.ExecutionRef
	err := tx.QueryRowContext(ctx, `SELECT coalesce(c.mode,'shared'),coalesce(c.binding_id,''),coalesce(c.generation,0),coalesce(c.revision,0),coalesce(b.project_binding_revision,0),p.workspace_json FROM projects p LEFT JOIN conversation_execution c ON c.conversation_id=? AND c.project_id=p.id LEFT JOIN execution_bindings b ON b.id=c.binding_id WHERE p.id=?`, t.ConversationID, t.ProjectID).Scan(&mode, &ref.BindingID, &ref.Generation, &ref.SelectionRevision, &ref.ProjectBindingRevision, &raw)
	if err != nil {
		return err
	}
	if mode == "closed" {
		return ErrExecutionClosed
	}
	if x := gate.expected; x != nil && (x.Mode != mode || x.BindingID != ref.BindingID || x.Generation != ref.Generation || x.SelectionRevision != ref.SelectionRevision) {
		return ErrExecutionSelection
	}
	if mode == "shared" {
		var creating bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM execution_operations WHERE conversation_id=? AND action='create' AND state IN ('preparing','applying','needs_reconciliation'))`, t.ConversationID).Scan(&creating); err != nil {
			return err
		}
		if creating {
			return ErrExecutionBusy
		}
		if t.ParentID != "" {
			var managed bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_execution WHERE task_id=?)`, t.ParentID).Scan(&managed); err != nil {
				return err
			}
			if managed {
				return ErrExecutionTask
			}
		}
		return nil
	}
	if ref.BindingID == "" || mode != "managed_worktree" {
		return ErrExecutionChanged
	}
	w, err := decodeWorkspace(raw)
	if err != nil {
		return err
	}
	if w.IsRemote() {
		return ErrIsolationRemote
	}
	if err = checkExecutionModel(ctx, tx, t.AssignedEmployeeID, t.ID, nil); err != nil {
		return err
	}
	if t.Loop != nil && t.Loop.Workflow != nil {
		for _, step := range t.Loop.Workflow.Steps {
			if err = checkExecutionModel(ctx, tx, step.EmployeeID, "", nil); err != nil {
				return err
			}
		}
	}
	if gate.denyManaged {
		return ErrExecutionBroker
	}
	return freezeExecutionTask(ctx, tx, t, ref)
}
func checkExecutionRetry(ctx context.Context, tx *sql.Tx, source string) error {
	var stale bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t LEFT JOIN task_execution x ON x.task_id=t.id LEFT JOIN conversation_execution c ON c.conversation_id=t.conversation_id WHERE t.id=? AND (coalesce(c.binding_id,'')<>coalesce(x.binding_id,'') OR c.mode='closed' OR x.generation<>c.generation OR x.selection_revision<>c.revision))`, source).Scan(&stale)
	if err != nil {
		return err
	}
	if stale {
		return ErrExecutionTask
	}
	return nil
}
func (s *Store) ExecutionScope(ctx context.Context, project, scope string) (core.ExecutionBinding, error) {
	return scanExecution(s.db.QueryRowContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE project_id=? AND scope=?`, project, scope))
}
func (s *Store) ExecutionBusy(ctx context.Context, id string) (bool, error) {
	var busy bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_execution x JOIN tasks t ON x.task_id=t.id WHERE x.binding_id=? AND t.status IN ('running','pending')) OR EXISTS(SELECT 1 FROM run_execution WHERE binding_id=? AND released_at IS NULL) OR EXISTS(SELECT 1 FROM command_jobs j JOIN task_execution x ON x.task_id=j.task_id WHERE x.binding_id=? AND (j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`)))`, id, id, id).Scan(&busy)
	return busy, err
}
func (s *Store) ManagedScopes(ctx context.Context, project string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope,identity FROM managed_restore_roots m WHERE owner=? AND NOT EXISTS(SELECT 1 FROM execution_bindings b WHERE b.project_id=m.owner AND b.scope=m.scope AND (b.conversation_id IS NOT NULL OR b.state NOT IN ('ready','retained')))`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var scope, id string
		if err = rows.Scan(&scope, &id); err != nil {
			return nil, err
		}
		out[scope] = id
	}
	return out, rows.Err()
}

func (s *Store) CheckExecutionRun(ctx context.Context, h ExecutionHolder, owner string) error {
	var valid bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_execution r JOIN execution_bindings b ON r.binding_id=b.id AND r.generation=b.generation AND r.lease_epoch=b.lease_epoch JOIN task_execution t ON t.task_id=r.task_id JOIN conversation_execution c ON c.conversation_id=b.conversation_id AND c.binding_id=b.id AND c.revision=t.selection_revision WHERE r.run_id=? AND r.task_id=? AND b.id=? AND b.generation=? AND b.lease_epoch=? AND b.lease_owner=? AND b.lease_purpose='execute' AND b.state='leased' AND b.lease_expires_at>unixepoch('subsec')*1000 AND r.released_at IS NULL AND b.project_binding_revision=coalesce((SELECT binding_revision FROM project_permissions WHERE project_id=b.project_id),0))`, h.RunID, h.TaskID, h.BindingID, h.Generation, h.LeaseEpoch, owner).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrExecutionLease
	}
	return nil
}

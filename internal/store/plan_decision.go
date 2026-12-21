package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"botsteam/internal/core"
)

type PlanDecision struct {
	RequestID string        `json:"request_id"`
	ID        string        `json:"draft_id"`
	Revision  int           `json:"revision"`
	Digest    string        `json:"plan_digest"`
	Action    string        `json:"action"`
	Comments  []PlanComment `json:"comments,omitempty"`
}
type PlanResponse struct {
	RequestID string          `json:"request_id"`
	Root      string          `json:"root_task_id"`
	Revision  int             `json:"revision"`
	Action    string          `json:"action"`
	State     string          `json:"state"`
	Next      int             `json:"next_revision,omitempty"`
	Receipt   json.RawMessage `json:"receipt,omitempty"`
}

func (s *Store) PlanResponse(ctx context.Context, root, id, digest string) (*PlanResponse, error) {
	var hash, raw string
	err := s.db.QueryRowContext(ctx, `SELECT request_digest,response_json FROM task_plan_decisions WHERE root_task_id=? AND request_id=?`, root, id).Scan(&hash, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if digest != "" && hash != digest {
		return nil, ErrPlanConflict
	}
	var out PlanResponse
	err = json.Unmarshal([]byte(raw), &out)
	return &out, err
}

type PlanDirectory struct {
	Path          string
	Device, Inode uint64
}
type PlanBinding struct {
	Directory                                                        PlanDirectory
	Project, Conversation, Leader, Root, Workspace, Model, Selection string
	Control                                                          int
	Revision, SelectionRevision                                      int64
	Members                                                          map[string]string
	Dependencies                                                     map[string]string
}

func planBinding(ctx context.Context, q rowQuerier, root string, members, deps []string, directory PlanDirectory) (string, error) {
	b := PlanBinding{Directory: directory, Members: map[string]string{}, Dependencies: map[string]string{}}
	if err := readPlanRoot(ctx, q, root, &b); err != nil {
		return "", err
	}
	for _, id := range append(members, b.Leader) {
		emp, err := scanEmployee(q.QueryRowContext(ctx, `SELECT `+employeeColumns+` FROM employees WHERE id=?`, id))
		if err != nil || CheckDispatchEmployee(emp) != nil {
			return "", ErrPlanStale
		}
		b.Members[id] = planMemberDigest(emp)
	}
	if err := readPlanDependencies(ctx, q, &b, deps); err != nil {
		return "", err
	}
	raw, err := json.Marshal(b)
	return string(raw), err
}
func planMemberDigest(emp *core.Employee) string {
	raw, _ := json.Marshal(emp)
	return PlanHash(string(raw))
}
func readPlanRoot(ctx context.Context, q rowQuerier, root string, b *PlanBinding) error {
	return q.QueryRowContext(ctx, `SELECT t.project_id,t.conversation_id,t.assigned_employee_id,p.root_path,p.workspace_json,coalesce(m.selection_json,''),coalesce(x.binding_id,''),coalesce(x.revision,0),coalesce(pp.binding_revision,0),coalesce(c.revision,0) FROM tasks t JOIN projects p ON p.id=t.project_id AND p.leader_employee_id=t.assigned_employee_id LEFT JOIN task_model_snapshots m ON m.task_id=t.id LEFT JOIN conversation_execution x ON x.conversation_id=t.conversation_id LEFT JOIN project_permissions pp ON pp.project_id=t.project_id LEFT JOIN task_controls c ON c.task_id=t.id WHERE t.id=? AND t.status IN ('pending','running') AND NOT coalesce(c.user_interrupted,0) AND NOT coalesce(c.dispatch_paused,0)`, root).Scan(&b.Project, &b.Conversation, &b.Leader, &b.Root, &b.Workspace, &b.Model, &b.Selection, &b.SelectionRevision, &b.Revision, &b.Control)
}
func readPlanDependencies(ctx context.Context, q rowQuerier, b *PlanBinding, deps []string) error {
	if len(deps) == 0 {
		return nil
	}
	ids, err := json.Marshal(deps)
	if err != nil {
		return err
	}
	var raw string
	err = q.QueryRowContext(ctx, `SELECT json_group_object(t.id,t.status||':'||coalesce(h.revision,0)||':'||coalesce(c.revision,0)) FROM json_each(?) d JOIN tasks t ON t.id=d.value LEFT JOIN handoffs h ON h.task_id=t.id LEFT JOIN task_controls c ON c.task_id=t.id WHERE t.status='completed' AND t.project_id=? AND t.conversation_id=?`, string(ids), b.Project, b.Conversation).Scan(&raw)
	if err != nil {
		return err
	}
	if err = json.Unmarshal([]byte(raw), &b.Dependencies); err != nil {
		return err
	}
	for _, id := range deps {
		if b.Dependencies[id] == "" {
			return ErrPlanStale
		}
	}
	return nil
}
func (s *Store) PlanBinding(ctx context.Context, root string, members, deps []string, directory PlanDirectory) (string, error) {
	return planBinding(ctx, s.db, root, members, deps, directory)
}
func (s *Store) DecidePlan(ctx context.Context, d Draft, x PlanDecision, hash string, tasks []*core.Task, payload string) (*PlanResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := &PlanResponse{Root: d.Root, RequestID: x.RequestID, Revision: x.Revision, Action: x.Action}
	now := time.Now().UTC()
	var comments any
	if len(x.Comments) > 0 {
		raw, _ := json.Marshal(x.Comments)
		comments = string(raw)
	}
	switch x.Action {
	case "approve":
		out.State = "approved"
	case "cancel":
		out.State = "cancelled"
	case "revise":
		out.State = "superseded"
		out.Next = x.Revision + 1
	default:
		return nil, ErrPlanInvalid
	}
	res, err := tx.ExecContext(ctx, `UPDATE task_plan_drafts SET state=?,updated_at=?,decided_at=?,comments_json=coalesce(?,comments_json) WHERE root_task_id=? AND draft_id=? AND revision=? AND plan_digest=? AND state='awaiting_confirmation' AND EXISTS(SELECT 1 FROM tasks WHERE id=? AND status='pending') AND NOT EXISTS(SELECT 1 FROM tasks WHERE parent_id=?) AND NOT EXISTS(SELECT 1 FROM task_controls WHERE task_id=? AND (user_interrupted OR dispatch_paused))`, out.State, now, now, comments, d.Root, x.ID, x.Revision, x.Digest, d.Root, d.Root, d.Root)
	if err = executionOne(res, err, ErrPlanRevision); err != nil {
		return nil, err
	}
	switch x.Action {
	case "approve":
		if err = validateTaskPlan(tasks, payload); err != nil || tasks[0].ParentID != d.Root {
			return nil, ErrPlanInvalid
		}
		var b PlanBinding
		if err = json.Unmarshal([]byte(d.Binding), &b); err != nil {
			return nil, ErrPlanStale
		}
		var members, deps []string
		for id := range b.Members {
			members = append(members, id)
		}
		for id := range b.Dependencies {
			deps = append(deps, id)
		}
		actual, err := planBinding(ctx, tx, d.Root, members, deps, b.Directory)
		if err != nil || actual != d.Binding || PlanHash(d.Plan, string(d.Preview), actual) != x.Digest {
			return nil, ErrPlanStale
		}
		if err = insertTasksTx(ctx, tx, tasks, payload, true, core.ExecutionRef{}); err != nil {
			return nil, err
		}
		out.Receipt = json.RawMessage(payload)
	case "revise":
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_plan_drafts(root_task_id,revision,draft_id,state,source_revision,created_at,updated_at) VALUES(?,?,?,'drafting',?,?,?)`, d.Root, out.Next, core.NewID("draft"), x.Revision, now, now); err != nil {
			return nil, err
		}
	case "cancel":
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='cancelled',updated_at=?,result_summary='Plan cancelled before dispatch' WHERE id=?`, now, d.Root); err != nil {
			return nil, err
		}
		if err = controlEvent(ctx, tx, d.Root, "task_cancelled", map[string]string{"summary": "Plan cancelled before dispatch"}); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_plan_decisions VALUES(?,?,?,?,?,?,?)`, d.Root, x.RequestID, x.Revision, x.Action, hash, string(raw), now); err != nil {
		return nil, err
	}
	if err = controlEvent(ctx, tx, d.Root, "plan_decision", map[string]any{"revision": x.Revision, "action": x.Action, "request_id": x.RequestID}); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE task_plan_drafts SET decision_event_id=last_insert_rowid() WHERE root_task_id=? AND revision=?`, d.Root, x.Revision); err != nil {
		return nil, err
	}
	return out, s.commitEvents(ctx, tx, d.Root)
}
func (s *Store) PlanEvents(ctx context.Context, root string, revision int) ([]core.Event, error) {
	rows, err := s.db.QueryContext(ctx, `WITH decision AS (SELECT coalesce(decision_event_id,(SELECT max(id) FROM events WHERE task_id=? AND type='task_phase')) AS last_id, state FROM task_plan_drafts WHERE root_task_id=? AND revision=?)
 SELECT id,task_id,run_id,type,payload,created_at FROM events,decision WHERE id=last_id OR (state='approved' AND id<last_id AND (task_id=? AND type='team_plan' OR type='task_created' AND task_id IN (SELECT id FROM tasks WHERE parent_id=?))) OR (state='cancelled' AND id<last_id AND task_id=? AND type='task_cancelled') ORDER BY id`, root, root, revision, root, root, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Event
	for rows.Next() {
		var v core.Event
		if err = rows.Scan(&v.ID, &v.TaskID, &v.RunID, &v.Type, &v.Payload, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

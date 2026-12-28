package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"botsteam/internal/core"
)

var (
	ErrPlanACP      = errors.New("plan_first_acp_unsupported")
	ErrPlanReadonly = errors.New("plan_first_readonly_unavailable")
	ErrPlanStale    = errors.New("plan_stale")
	ErrPlanRevision = errors.New("plan_revision_conflict")
	ErrPlanConflict = errors.New("plan_request_conflict")
	ErrPlanInvalid  = errors.New("invalid_plan_decision")
)

func (s *Store) migratePlans(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS task_plan_drafts(
 root_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,revision INTEGER NOT NULL,draft_id TEXT NOT NULL UNIQUE,
 state TEXT NOT NULL CHECK(state IN ('drafting','awaiting_confirmation','approved','superseded','cancelled')),
 plan_id TEXT NOT NULL DEFAULT '',plan_json TEXT NOT NULL DEFAULT '{}',plan_digest TEXT NOT NULL DEFAULT '',preview_json TEXT NOT NULL DEFAULT '{}',binding_json TEXT NOT NULL DEFAULT '{}',proposal_run_id TEXT NOT NULL DEFAULT '',source_revision INTEGER NOT NULL DEFAULT 0,comments_json TEXT NOT NULL DEFAULT '[]',created_at DATETIME NOT NULL,updated_at DATETIME NOT NULL,decided_at DATETIME,decision_event_id INTEGER,PRIMARY KEY(root_task_id,revision));
 CREATE UNIQUE INDEX IF NOT EXISTS task_plan_open ON task_plan_drafts(root_task_id) WHERE state IN ('drafting','awaiting_confirmation');
 CREATE TABLE IF NOT EXISTS task_plan_decisions(root_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, request_id TEXT NOT NULL, revision INTEGER NOT NULL, action TEXT NOT NULL,request_digest TEXT NOT NULL,response_json TEXT NOT NULL,created_at DATETIME NOT NULL,PRIMARY KEY(root_task_id,request_id), UNIQUE(root_task_id,revision));
 CREATE TRIGGER IF NOT EXISTS plan_block_child BEFORE INSERT ON tasks WHEN NEW.parent_id<>'' AND EXISTS(SELECT 1 FROM task_plan_drafts WHERE root_task_id=NEW.parent_id AND state IN ('drafting','awaiting_confirmation','cancelled')) BEGIN SELECT RAISE(ABORT,'plan_confirmation_required');END;
 CREATE TRIGGER IF NOT EXISTS plan_close AFTER UPDATE OF status ON tasks WHEN NEW.status NOT IN ('pending','running') AND NEW.parent_id='' BEGIN UPDATE task_plan_drafts SET state='cancelled',updated_at=NEW.updated_at,decided_at=NEW.updated_at WHERE root_task_id=NEW.id AND state IN ('drafting','awaiting_confirmation');END;
 CREATE TABLE IF NOT EXISTS task_phase_timings(task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE, data TEXT NOT NULL);`)
	return err
}
func beginPlan(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	if t.Mode != core.ModeLeader || t.ParentID != "" || t.Loop != nil || t.Channel != core.ChannelProject || len(t.AttachmentIDs) != 0 {
		return ErrPlanInvalid
	}
	var provider, model string
	if err := tx.QueryRowContext(ctx, `SELECT e.provider_id,coalesce(m.selection_json,'') FROM employees e LEFT JOIN task_model_snapshots m ON m.task_id=? WHERE e.id=?`, t.ID, t.AssignedEmployeeID).Scan(&provider, &model); err != nil {
		return err
	}
	if model != "" {
		var sel core.ModelSelection
		if err := json.Unmarshal([]byte(model), &sel); err != nil {
			return err
		}
		provider = sel.ProviderID
	}
	if core.IsACPProvider(provider) {
		return ErrPlanACP
	}
	now := time.Now().UTC()
	t.PlanState = "drafting"
	_, err := tx.ExecContext(ctx, `INSERT INTO task_plan_drafts(root_task_id,revision,draft_id,state,created_at,updated_at) VALUES(?,1,?,'drafting',?,?)`, t.ID, core.NewID("draft"), now, now)
	return err
}

type PlanComment struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}
type Draft struct {
	Root               string          `json:"root_task_id"`
	Project            string          `json:"project_id"`
	Conversation       string          `json:"conversation_id"`
	ID                 string          `json:"draft_id"`
	Revision           int             `json:"revision"`
	State              string          `json:"state"`
	Digest             string          `json:"plan_digest"`
	Preview            json.RawMessage `json:"plan"`
	Comments           []PlanComment   `json:"comments"`
	Source             int             `json:"source_revision"`
	Plan, Binding, Run string          `json:"-"`
}

// The proposal tool set is read-only. Bound replay and leave the draft,
// approval digest and team_plan receipt untouched.
func (s *Store) ApprovedPlanReads(ctx context.Context, draft Draft) ([]core.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT type,payload FROM (
 SELECT e.id,e.type,e.payload FROM task_plan_drafts d JOIN events e ON e.task_id=d.root_task_id AND e.run_id=d.proposal_run_id
 WHERE d.root_task_id=? AND d.revision=? AND d.proposal_run_id=? AND d.state='approved' AND e.id<d.decision_event_id
 AND e.type IN ('tool_execution_start','tool_execution_end') ORDER BY e.id DESC LIMIT 96)
 WHERE json_extract(payload,'$.toolName') IN ('read','read_batch') ORDER BY id`, draft.Root, draft.Revision, draft.Run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []core.Event
	for rows.Next() {
		var ev core.Event
		if err := rows.Scan(&ev.Type, &ev.Payload); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

func (s *Store) Drafts(ctx context.Context, id string) ([]Draft, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.project_id,t.conversation_id,d.draft_id,d.revision,d.state,d.plan_digest,d.preview_json,d.comments_json,d.source_revision,d.plan_json,d.binding_json,d.proposal_run_id FROM task_plan_drafts d JOIN tasks t ON d.root_task_id=t.id WHERE t.id=? ORDER BY revision DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Draft{}
	for rows.Next() {
		var d Draft
		var p, c string
		if err = rows.Scan(&d.Root, &d.Project, &d.Conversation, &d.ID, &d.Revision, &d.State, &d.Digest, &p, &c, &d.Source, &d.Plan, &d.Binding, &d.Run); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(c), &d.Comments); err != nil {
			return nil, err
		}
		d.Preview = json.RawMessage(p)
		out = append(out, d)
	}
	return out, rows.Err()
}
func (s *Store) ProjectPlans(ctx context.Context, project string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.root_task_id,d.state FROM task_plan_drafts d JOIN tasks t ON t.id=d.root_task_id WHERE t.project_id=? AND d.state<>'superseded'`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err = rows.Scan(&id, &state); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}
func (s *Store) PendingPlans(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT draft_id,root_task_id FROM task_plan_drafts WHERE state='awaiting_confirmation'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, root string
		if err = rows.Scan(&id, &root); err != nil {
			return nil, err
		}
		out[id] = root
	}
	return out, rows.Err()
}
func PlanHash(parts ...string) string {
	b, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (s *Store) Propose(ctx context.Context, id, run, planID, plan, preview, binding string, rev int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE task_plan_drafts SET plan_id=?,plan_json=?,preview_json=?,binding_json=?,plan_digest=?,proposal_run_id=?,updated_at=? WHERE root_task_id=? AND revision=? AND state='drafting' AND proposal_run_id='' AND EXISTS(SELECT 1 FROM runs WHERE task_id=? AND id=? AND finished_at IS NULL)`, planID, plan, preview, binding, PlanHash(plan, preview, binding), run, time.Now().UTC(), id, rev, id, run)
	return executionOne(res, err, ErrPlanRevision)
}
func (s *Store) AwaitPlan(ctx context.Context, id, run string, rev int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE task_plan_drafts SET state='awaiting_confirmation',updated_at=? WHERE root_task_id=? AND revision=? AND state='drafting' AND proposal_run_id=? AND plan_digest<>'' AND EXISTS(SELECT 1 FROM tasks WHERE id=? AND status='pending') AND NOT EXISTS(SELECT 1 FROM runs WHERE task_id=? AND finished_at IS NULL) AND NOT EXISTS(SELECT 1 FROM task_controls WHERE task_id=? AND (user_interrupted OR dispatch_paused))`, time.Now().UTC(), id, rev, run, id, id, id)
	if err = executionOne(res, err, ErrPlanRevision); err != nil {
		return err
	}
	if err = controlEvent(ctx, tx, id, "task_phase", map[string]string{"phase": "awaiting_confirmation"}); err != nil {
		return err
	}
	return s.commitEvents(ctx, tx, id)
}
func checkPendingPlans(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT root_task_id,plan_json,preview_json,binding_json,plan_digest,EXISTS(SELECT 1 FROM tasks t JOIN runs r ON r.task_id=t.id WHERE t.id=root_task_id AND t.status='pending' AND t.parent_id='' AND r.id=proposal_run_id AND r.finished_at IS NOT NULL) AND NOT EXISTS(SELECT 1 FROM tasks WHERE parent_id=root_task_id) AND NOT EXISTS(SELECT 1 FROM runs WHERE task_id=root_task_id AND finished_at IS NULL) AND NOT EXISTS(SELECT 1 FROM task_controls WHERE task_id=root_task_id AND (user_interrupted OR dispatch_paused)) FROM task_plan_drafts WHERE state='awaiting_confirmation'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var bad []string
	for rows.Next() {
		var id, p, v, b, d string
		var valid bool
		if err = rows.Scan(&id, &p, &v, &b, &d, &valid); err != nil {
			return err
		}
		if !valid || d != PlanHash(p, v, b) {
			bad = append(bad, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range bad {
		if _, err = tx.ExecContext(ctx, `UPDATE task_plan_drafts SET state='cancelled',decided_at=?,updated_at=? WHERE root_task_id=? AND state='awaiting_confirmation'`, time.Now().UTC(), time.Now().UTC(), id); err != nil {
			return err
		}
	}
	return nil
}

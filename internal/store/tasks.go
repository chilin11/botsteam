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
	"unicode/utf8"
)

type scanner interface{ Scan(...any) error }

const taskColumns = `id,project_id,parent_id,title,description,assigned_employee_id,mode,status,result_summary,result_commit_sha,created_at,updated_at,input_handoff_json,input_version,dependency_ids_json`

func scanTask(row scanner) (*core.Task, error) {
	var t core.Task
	var input, deps string
	err := row.Scan(&t.ID, &t.ProjectID, &t.ParentID, &t.Title, &t.Description, &t.AssignedEmployeeID, &t.Mode, &t.Status, &t.ResultSummary, &t.ResultCommitSHA, &t.CreatedAt, &t.UpdatedAt, &input, &t.InputVersion, &deps)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(input), &t.InputHandoff); err != nil {
		return nil, fmt.Errorf("task input: %w", err)
	}
	if err = json.Unmarshal([]byte(deps), &t.DependencyTaskIDs); err != nil {
		return nil, err
	}
	return &t, nil
}
func (s *Store) CreateTask(ctx context.Context, t *core.Task) error {
	if t == nil || t.ID == "" || t.ProjectID == "" || t.AssignedEmployeeID == "" || strings.TrimSpace(t.Title) == "" {
		return errors.New("task id, project, employee and title required")
	}
	if t.Mode != core.ModeDirect && t.Mode != core.ModeLeader {
		return errors.New("invalid execution mode")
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
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM employees WHERE id=?`, t.AssignedEmployeeID).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return errors.New("assigned employee not found")
	}
	if t.ParentID != "" {
		var project string
		var status core.TaskStatus
		if err = tx.QueryRowContext(ctx, `SELECT project_id,status FROM tasks WHERE id=?`, t.ParentID).Scan(&project, &status); err != nil {
			return fmt.Errorf("parent: %w", err)
		}
		if project != t.ProjectID || (status != core.TaskRunning && status != core.TaskPending) {
			return errors.New("parent must be running or pending in same project")
		}
	}
	seen := map[string]bool{}
	for _, id := range t.DependencyTaskIDs {
		if seen[id] || id == t.ID {
			return errors.New("invalid duplicate/self dependency")
		}
		seen[id] = true
		var project, parent string
		if err = tx.QueryRowContext(ctx, `SELECT project_id,parent_id FROM tasks WHERE id=?`, id).Scan(&project, &parent); err != nil {
			return fmt.Errorf("dependency: %w", err)
		}
		if project != t.ProjectID || parent != t.ParentID || t.ParentID == "" {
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
	_, err = tx.ExecContext(ctx, `INSERT INTO tasks (`+taskColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.ParentID, t.Title, t.Description, t.AssignedEmployeeID, t.Mode, t.Status, t.ResultSummary, t.ResultCommitSHA, t.CreatedAt, t.UpdatedAt, string(input), t.InputVersion, string(deps))
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) GetTask(ctx context.Context, id string) (*core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, err := scanTask(s.db.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h core.HandoffContract
	var files string
	err = s.db.QueryRowContext(ctx, `SELECT task_id,source_employee_id,commit_sha,summary,api_spec,changed_files_json,test_evidence,unresolved_issues,revision,created_at FROM handoffs WHERE task_id=?`, id).Scan(&h.SourceTaskID, &h.SourceEmployeeID, &h.CommitSHA, &h.Summary, &h.APISpec, &files, &h.TestEvidence, &h.UnresolvedIssues, &h.Revision, &h.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(files), &h.ChangedFiles); err != nil {
		return nil, err
	}
	t.Handoff = &h
	return t, nil
}
func (s *Store) listTasks(ctx context.Context, where string, args ...any) ([]core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE `+where+` ORDER BY created_at,id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []core.Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *t)
	}
	return list, rows.Err()
}
func (s *Store) ListTasksByProject(ctx context.Context, id string) ([]core.Task, error) {
	return s.listTasks(ctx, `project_id=?`, id)
}
func (s *Store) ListSubtasks(ctx context.Context, id string) ([]core.Task, error) {
	return s.listTasks(ctx, `parent_id=?`, id)
}
func (s *Store) ListActiveTasksByProject(ctx context.Context, id string) ([]core.Task, error) {
	return s.listTasks(ctx, `project_id=? AND status IN ('pending','running')`, id)
}
func Terminal(status core.TaskStatus) bool {
	return status == core.TaskCompleted || status == core.TaskFailed || status == core.TaskCancelled || status == core.TaskInterrupted
}
func (s *Store) UpdateTaskStatus(ctx context.Context, id string, status core.TaskStatus) error {
	switch status {
	case core.TaskPending, core.TaskRunning, core.TaskCompleted, core.TaskFailed, core.TaskCancelled, core.TaskInterrupted:
	default:
		return errors.New("invalid task status")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE tasks SET status=?,updated_at=? WHERE id=? AND status IN ('pending','running')`, status, time.Now().UTC(), id)
	return err
}
func validateHandoff(h *core.HandoffContract) error {
	if len(h.Summary) > 8192 || len(h.APISpec) > 4096 || len(h.TestEvidence) > 2048 || len(h.UnresolvedIssues) > 2048 || len(h.ChangedFiles) > 64 || len(h.CommitSHA) > 128 {
		return errors.New("handoff exceeds bounded field limits")
	}
	for _, f := range h.ChangedFiles {
		if len(f) > 512 {
			return errors.New("handoff path exceeds limit")
		}
	}
	return nil
}
func saveHandoffTx(ctx context.Context, tx *sql.Tx, h *core.HandoffContract) error {
	if err := validateHandoff(h); err != nil {
		return err
	}
	var revision int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(revision),0)+1 FROM handoff_revisions WHERE task_id=?`, h.SourceTaskID).Scan(&revision); err != nil {
		return err
	}
	h.Revision = revision
	h.CreatedAt = time.Now().UTC()
	files, _ := json.Marshal(h.ChangedFiles)
	data, _ := json.Marshal(h)
	_, err := tx.ExecContext(ctx, `INSERT INTO handoff_revisions VALUES(?,?,?)`, h.SourceTaskID, h.Revision, string(data))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO handoffs(task_id,source_employee_id,commit_sha,summary,api_spec,changed_files_json,test_evidence,unresolved_issues,revision,created_at) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(task_id) DO UPDATE SET source_employee_id=excluded.source_employee_id,commit_sha=excluded.commit_sha,summary=excluded.summary,api_spec=excluded.api_spec,changed_files_json=excluded.changed_files_json,test_evidence=excluded.test_evidence,unresolved_issues=excluded.unresolved_issues,revision=excluded.revision,created_at=excluded.created_at`, h.SourceTaskID, h.SourceEmployeeID, h.CommitSHA, h.Summary, h.APISpec, string(files), h.TestEvidence, h.UnresolvedIssues, h.Revision, h.CreatedAt)
	return err
}
func (s *Store) SaveHandoff(ctx context.Context, h *core.HandoffContract) error {
	if h == nil {
		return errors.New("handoff required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = saveHandoffTx(ctx, tx, h); err != nil {
		return err
	}
	return tx.Commit()
}

// FinalizeTask commits the task, run and output together; terminal tasks are never rewritten.
func (s *Store) FinalizeTask(ctx context.Context, taskID, runID string, status core.TaskStatus, runStatus core.RunStatus, summary, errMsg string, h *core.HandoffContract) error {
	if !Terminal(status) {
		return errors.New("terminal task status required")
	}
	if len(summary) > 8192 {
		return errors.New("summary exceeds limit")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,result_summary=?,updated_at=? WHERE id=? AND status IN ('pending','running')`, status, summary, now, taskID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil
	}
	if runID != "" {
		code := 0
		if runStatus != core.RunSettled {
			code = 1
		}
		if runStatus == core.RunAborted {
			code = 130
		}
		if _, err = tx.ExecContext(ctx, `UPDATE runs SET status=?,error_message=?,exit_code=?,finished_at=? WHERE id=? AND task_id=? AND finished_at IS NULL`, runStatus, errMsg, code, now, runID, taskID); err != nil {
			return err
		}
	}
	if h != nil {
		h.SourceTaskID = taskID
		if err = saveHandoffTx(ctx, tx, h); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(map[string]any{"status": status, "summary": summary})
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, taskID, runID, "task_"+string(status), string(payload), now); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) RecoverInterruptedRuns(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET status='aborted',exit_code=130,error_message='engine restarted; run interrupted',finished_at=? WHERE finished_at IS NULL`, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='interrupted',result_summary=CASE WHEN result_summary='' THEN 'Engine restarted before task finished; inspect workspace before retry.' ELSE result_summary END,updated_at=? WHERE status IN ('pending','running')`, now); err != nil {
		return err
	}
	return tx.Commit()
}

// BoundText limits UTF-8 bytes, with an explicit marker; task goals never use this helper.
func BoundText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const marker = "\n[bounded]"
	end := max - len(marker)
	if end < 0 {
		return ""
	}
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + marker
}
func (s *Store) ListEventsForProject(ctx context.Context, projectID string, afterID int64, limit int) ([]core.Event, error) {
	if projectID == "" {
		return nil, errors.New("project_id required")
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at FROM events e JOIN tasks t ON t.id=e.task_id WHERE t.project_id=? AND e.id>? ORDER BY e.id LIMIT ?`, projectID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Event{}
	for rows.Next() {
		var e core.Event
		if err = rows.Scan(&e.ID, &e.TaskID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

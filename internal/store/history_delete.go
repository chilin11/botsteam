package store

import (
	"context"
	"errors"
	"strings"
)

var ErrHistoryNotFound = errors.New("project or conversation not found")
var ErrHistoryBusy = errors.New("history still has running, queued or unconfirmed cleanup; wait for it to settle before deleting")

// Include legacy descendants whose conversation_id was not backfilled. Every
// statement uses the same bounded-parameter selector, independent of task count.
const historySelection = `WITH RECURSIVE history_tasks(id) AS (
 SELECT id FROM tasks WHERE project_id=? AND (?='' OR conversation_id=?)
 UNION SELECT t.id FROM tasks t JOIN history_tasks p ON t.parent_id=p.id WHERE t.project_id=?
) `

// Every writer pairs a Run with its own task_id, so the run_id branch only
// matters for rows with an empty task_id; scoping it keeps both branches on
// ix_events_task instead of scanning all events.
const historyEventsDelete = `DELETE FROM events WHERE task_id IN (SELECT id FROM history_tasks) OR (task_id='' AND run_id IN (SELECT id FROM runs WHERE task_id IN (SELECT id FROM history_tasks)))`

func historyArgs(projectID, conversationID string) []any {
	return []any{projectID, conversationID, conversationID, projectID}
}

// HistoryTaskIDs lets Engine check process/compaction ownership while it holds
// its admission mutex. DeleteHistory repeats the durable checks transactionally.
func (s *Store) HistoryTaskIDs(ctx context.Context, projectID, conversationID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, historySelection+`SELECT id FROM history_tasks`, historyArgs(projectID, conversationID)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeleteHistory removes application records only: never project files, SSH
// connections, credentials or Pi's independently retained private cache files.
// Empty conversationID deletes the project; otherwise only that conversation.
func (s *Store) DeleteHistory(ctx context.Context, projectID, conversationID string) error {
	if projectID == "" || strings.HasPrefix(projectID, "direct_") {
		return ErrHistoryNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id=?`, projectID).Scan(&exists); err != nil {
		return err
	}
	if exists != 1 {
		return ErrHistoryNotFound
	}
	if conversationID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM conversations WHERE id=? AND project_id=?`, conversationID, projectID).Scan(&exists); err != nil {
			return err
		}
		if exists != 1 {
			return ErrHistoryNotFound
		}
	}
	var liveWorkspace bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM execution_bindings WHERE project_id=? AND (?='' OR conversation_id=?) AND state<>'removed')`, projectID, conversationID, conversationID).Scan(&liveWorkspace); err != nil {
		return err
	}
	if liveWorkspace {
		return ErrHistoryBusy
	}
	var activeLoops int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM loop_jobs WHERE project_id=? AND (?='' OR conversation_id=?) AND status='active'`, projectID, conversationID, conversationID).Scan(&activeLoops); err != nil {
		return err
	}
	if activeLoops != 0 {
		return ErrHistoryBusy
	}
	args := historyArgs(projectID, conversationID)
	for _, check := range []string{
		`SELECT count(*) FROM restore_operations WHERE task_id IN (SELECT id FROM history_tasks) AND state IN ('preparing','prepared','applying','needs_reconciliation')`,
		`SELECT count(*) FROM tasks WHERE id IN (SELECT id FROM history_tasks) AND status NOT IN ('completed','failed','cancelled','interrupted')`,
		`SELECT count(*) FROM runs WHERE task_id IN (SELECT id FROM history_tasks) AND (finished_at IS NULL OR finished_at='')`,
		`SELECT count(*) FROM remote_executions WHERE task_id IN (SELECT id FROM history_tasks) AND state!='cleaned'`,
	} {
		var live int
		if err := tx.QueryRowContext(ctx, historySelection+check, args...).Scan(&live); err != nil {
			return err
		}
		if live != 0 {
			return ErrHistoryBusy
		}
	}
	// The run association references both plans and tasks, so remove it first.
	for _, statement := range []string{
		`DELETE FROM loop_job_runs WHERE loop_id IN (SELECT id FROM loop_jobs WHERE project_id=? AND (?='' OR conversation_id=?))`,
		`DELETE FROM loop_jobs WHERE project_id=? AND (?='' OR conversation_id=?)`,
	} {
		if _, err := tx.ExecContext(ctx, statement, projectID, conversationID, conversationID); err != nil {
			return err
		}
	}
	// Long-term employee/project memories are independent of chat history. Only
	// task-private memories disappear with a conversation; project deletion also
	// removes that project's knowledge, not employee-owned cross-project lessons.
	for _, statement := range []string{
		`DELETE FROM memory_revisions WHERE memory_id IN (SELECT id FROM memories WHERE scope='task' AND task_id IN (SELECT id FROM history_tasks))`,
		`DELETE FROM memories WHERE scope='task' AND task_id IN (SELECT id FROM history_tasks)`,
		historyEventsDelete,
		`DELETE FROM remote_executions WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM handoff_revisions WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM handoffs WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM task_loop_workflows WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM task_loops WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM task_controls WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM task_workspaces WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM runs WHERE task_id IN (SELECT id FROM history_tasks)`,
		`DELETE FROM tasks WHERE id IN (SELECT id FROM history_tasks)`,
	} {
		if _, err := tx.ExecContext(ctx, historySelection+statement, args...); err != nil {
			return err
		}
	}
	if conversationID != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversations WHERE id=? AND project_id=?`, conversationID, projectID); err != nil {
			return err
		}
	} else {
		for _, statement := range []string{
			`DELETE FROM skill_revisions WHERE skill_id IN (SELECT id FROM skills WHERE project_id=?)`,
			`DELETE FROM skills WHERE project_id=?`,
			`DELETE FROM memory_revisions WHERE memory_id IN (SELECT id FROM memories WHERE project_id=? AND scope='project')`,
			`DELETE FROM memories WHERE project_id=? AND scope='project'`,
			`DELETE FROM conversations WHERE project_id=?`,
			`DELETE FROM execution_operations WHERE project_id=?`,
			`DELETE FROM execution_bindings WHERE project_id=? AND state='removed'`,
			`INSERT OR IGNORE INTO deleted_projects(id) VALUES(?)`,
			`DELETE FROM projects WHERE id=?`,
		} {
			if _, err := tx.ExecContext(ctx, statement, projectID); err != nil {
				return err
			}
		}
	}
	return s.commitMobileHistory(ctx, tx)
}

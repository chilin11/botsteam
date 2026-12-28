package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"botsteam/internal/core"
)

// An omitted conversation preserves the original project-wide API. Task rows,
// event pages and their replay high-water mark all use the same bound filter.
func historyScope(project, conversation string) (string, []any) {
	if conversation != "" {
		return `project_id=? AND conversation_id=?`, []any{project, conversation}
	}
	return `project_id=?`, []any{project}
}

// fillListedTasks runs under listTasks' read lock with its exact internal WHERE
// clause. No unbounded IN parameter list and no open rows while starting another
// query (the database pool intentionally has a single connection).
func (s taskReader) fillListedTasks(ctx context.Context, list []core.Task, where string, args ...any) error {
	byID := make(map[string]*core.Task, len(list))
	for i := range list {
		t := &list[i]
		byID[t.ID] = t
		t.Control = &core.TaskControl{TaskID: t.ID}
		t.Attachments = []core.Attachment{}
	}
	scope := `(SELECT id FROM tasks WHERE ` + where + `)`
	read := func(query string, visit func(*sql.Rows) error) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := visit(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := read(`SELECT task_id,`+attachmentColumns+` FROM attachments WHERE task_id IN `+scope+` ORDER BY task_id, ordinal`, func(rows *sql.Rows) error {
		var id string
		var a core.Attachment
		if err := rows.Scan(&id, &a.ID, &a.Name, &a.MIMEType, &a.Size, &a.Kind, &a.WorkspacePath); err != nil {
			return err
		}
		if t := byID[id]; t != nil {
			t.Attachments = append(t.Attachments, a)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := read(`SELECT l.task_id,l.criteria,l.max_rounds,COALESCE(w.workflow_json,''),COALESCE(r.loop_id,''),COALESCE(r.iteration,0) FROM task_loops l LEFT JOIN task_loop_workflows w ON w.task_id=l.task_id LEFT JOIN loop_job_runs r ON r.task_id=l.task_id WHERE l.task_id IN `+scope, func(rows *sql.Rows) error {
		var id, snapshot string
		var loop core.LoopConfig
		if err := rows.Scan(&id, &loop.Criteria, &loop.MaxRounds, &snapshot, &loop.JobID, &loop.Iteration); err != nil {
			return err
		}
		if snapshot != "" {
			var w core.Workflow
			if err := json.Unmarshal([]byte(snapshot), &w); err != nil {
				return fmt.Errorf("invalid loop workflow snapshot: %w", err)
			}
			loop.Workflow, loop.WorkflowID = &w, w.ID
		}
		if t := byID[id]; t != nil {
			t.Loop = &loop
		}
		return nil
	}); err != nil {
		return err
	}
	return read(`SELECT task_id,revision,user_interrupted,dispatch_paused,reason,blocked_by,retry_of,replacement_task_id FROM task_controls WHERE task_id IN `+scope, func(rows *sql.Rows) error {
		var c core.TaskControl
		if err := rows.Scan(&c.TaskID, &c.Revision, &c.UserInterrupted, &c.DispatchPaused, &c.Reason, &c.BlockedBy, &c.RetryOf, &c.ReplacementID); err != nil {
			return err
		}
		if t := byID[c.TaskID]; t != nil {
			t.Control = &c
		}
		return nil
	})
}

// Unknown executions are sparse; propagate their state upwards once rather
// than walking every listed task's entire subtree independently.
func (s *Store) ProjectCleanupPhases(ctx context.Context, project string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE affected(id,parent_id,own) AS (
 SELECT t.id,t.parent_id,1 FROM tasks t JOIN remote_executions x ON x.task_id=t.id WHERE x.state='unknown' AND t.project_id=?
 UNION SELECT p.id,p.parent_id,0 FROM tasks p JOIN affected a ON p.id=a.parent_id WHERE p.project_id=?
) SELECT id,MAX(own) FROM affected GROUP BY id`, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	phases := make(map[string]string)
	for rows.Next() {
		var id string
		var own bool
		if err := rows.Scan(&id, &own); err != nil {
			return nil, err
		}
		if own {
			phases[id] = "cleanup_unknown"
		} else {
			phases[id] = "waiting_cleanup"
		}
	}
	return phases, rows.Err()
}

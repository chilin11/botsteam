package store

import (
	"context"
	"encoding/json"
	"time"

	"botsteam/internal/core"
)

// TurnTasks resolves a member link to its own root, not the latest conversation task.
func (s *Store) TurnTasks(ctx context.Context, id, project string) ([]core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.project_id,t.parent_id,t.assigned_employee_id,t.status,t.kind,t.updated_at,t.dependency_ids_json,
 CASE WHEN t.kind='review' THEN substr(t.result_summary,1,2048) ELSE '' END,
 coalesce(h.changed_files_json,'[]'),coalesce(h.test_evidence,''),coalesce(h.revision,0)
 FROM tasks a JOIN tasks root ON root.id=CASE WHEN a.parent_id='' THEN a.id ELSE a.parent_id END AND root.project_id=a.project_id AND root.parent_id=''
 JOIN tasks t ON (t.id=root.id OR t.parent_id=root.id) AND t.project_id=root.project_id
 LEFT JOIN handoffs h ON h.task_id=t.id WHERE a.id=? AND (?='' OR a.project_id=?) ORDER BY t.id=root.id DESC,t.created_at,t.id`, id, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []core.Task
	for rows.Next() {
		var t core.Task
		var deps, files string
		var h core.HandoffContract
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.ParentID, &t.AssignedEmployeeID, &t.Status, &t.Kind, &t.UpdatedAt, &deps, &t.ResultSummary, &files, &h.TestEvidence, &h.Revision); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(deps), &t.DependencyTaskIDs); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(files), &h.ChangedFiles); err != nil {
			return nil, err
		}
		t.Handoff = &h
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

type TurnToolEvent struct {
	CommandEvent
	TaskID       string                        `json:"-"`
	At           time.Time                     `json:"-"`
	Action       string                        `json:"action"`
	Status       string                        `json:"status"`
	ChangedPaths []string                      `json:"changedPaths"`
	Changes      *struct{ Added, Removed int } `json:"changes"`
}

func (s *Store) TurnToolEvents(ctx context.Context, root core.Task, writes bool) ([]TurnToolEvent, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	filter := `(e.type='browser_action' OR (e.type IN ('tool_execution_start','tool_execution_end') AND json_extract(e.payload,'$.toolName') IN ('Browser','bash','powershell')))`
	if writes {
		filter = `e.type IN ('tool_execution_start','tool_execution_end') AND json_extract(e.payload,'$.toolName') IN ('write','edit')`
	}
	const limit = 4096
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.type,e.task_id,e.run_id,coalesce(r.status,''),e.created_at,e.payload
 FROM tasks t JOIN events e ON e.task_id=t.id LEFT JOIN runs r ON r.id=e.run_id AND r.task_id=e.task_id
 WHERE t.project_id=? AND (t.id=? OR t.parent_id=?) AND CASE WHEN json_valid(e.payload) THEN `+filter+` END ORDER BY e.id DESC LIMIT ?`, root.ProjectID, root.ID, root.ID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var events []TurnToolEvent
	for rows.Next() {
		if len(events) == limit {
			return events, true, nil
		}
		var ev TurnToolEvent
		var raw string
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.TaskID, &ev.RunID, &ev.RunStatus, &ev.At, &raw); err != nil {
			return nil, false, err
		}
		if json.Unmarshal([]byte(raw), &ev) == nil {
			events = append(events, ev)
		}
	}
	return events, false, rows.Err()
}

// Read current process state, never the output tail or delivery/session credentials.
func (s *Store) TurnCommandJobs(ctx context.Context, root core.Task) ([]CommandJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT j.id,j.task_id,j.employee_id,j.run_id,j.tool_call_id,j.state,j.exit_code,j.background,j.started_at FROM tasks t JOIN command_jobs j ON j.task_id=t.id AND j.project_id=t.project_id WHERE t.project_id=? AND (t.id=? OR t.parent_id=?) ORDER BY j.started_at,j.id`, root.ProjectID, root.ID, root.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []CommandJob
	for rows.Next() {
		var j CommandJob
		if err := rows.Scan(&j.ID, &j.TaskID, &j.Owner.EmployeeID, &j.RunID, &j.ToolCallID, &j.State, &j.ExitCode, &j.Background, &j.StartedAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// RestoreImpact projects invalidation separately from the historical verdicts.
type RestoreImpact struct {
	Count      int        `json:"restore_count,omitempty"`
	LastAt     *time.Time `json:"last_restored_at,omitempty"`
	Paths      []string   `json:"restored_paths,omitempty"`
	Reconciled bool       `json:"restore_reconciled,omitempty"`
	Uncertain  bool       `json:"restore_uncertain,omitempty"`
}

func (s *Store) TurnRestoreImpact(ctx context.Context, t core.Task) (RestoreImpact, error) {
	var out RestoreImpact
	rows, err := s.db.QueryContext(ctx, `SELECT e.created_at,e.type,e.payload FROM events e JOIN tasks t ON t.id=e.task_id WHERE t.id=? AND t.project_id=? AND e.type IN ('turn_restored','restore_reconciled') ORDER BY e.id`, t.ID, t.ProjectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var at time.Time
		var raw []byte
		var kind string
		var event struct {
			AppliedPaths []string `json:"applied_paths"`
			Paths        []string `json:"paths"`
		}
		if err := rows.Scan(&at, &kind, &raw); err != nil {
			return out, err
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return out, err
		}
		if kind == "restore_reconciled" {
			out.Reconciled = true
			// Legacy paths contained the entire manifest, not the applied subset.
			event.Paths = event.AppliedPaths
			if len(event.Paths) == 0 {
				continue
			}
		}
		out.Count++
		out.LastAt = &at
		for _, path := range event.Paths {
			if !seen[path] {
				seen[path] = true
				out.Paths = append(out.Paths, path)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM restore_operations WHERE project_id=? AND task_id=? AND state IN ('applying','needs_reconciliation'))`, t.ProjectID, t.ID).Scan(&out.Uncertain)
	return out, err
}

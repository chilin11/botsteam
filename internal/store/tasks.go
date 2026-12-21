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

const taskColumns = `id,project_id,parent_id,title,description,assigned_employee_id,mode,status,result_summary,result_commit_sha,created_at,updated_at,input_handoff_json,input_version,dependency_ids_json,channel,kind,conversation_id,read_only,persist`

func scanTask(row scanner) (*core.Task, error) {
	var t core.Task
	var input, deps string
	var readOnly int
	err := row.Scan(&t.ID, &t.ProjectID, &t.ParentID, &t.Title, &t.Description, &t.AssignedEmployeeID, &t.Mode, &t.Status, &t.ResultSummary, &t.ResultCommitSHA, &t.CreatedAt, &t.UpdatedAt, &input, &t.InputVersion, &deps, &t.Channel, &t.Kind, &t.ConversationID, &readOnly, &t.Persist)
	if err != nil {
		return nil, err
	}
	t.ReadOnly = readOnly != 0
	if err = json.Unmarshal([]byte(input), &t.InputHandoff); err != nil {
		return nil, fmt.Errorf("task input: %w", err)
	}
	if err = json.Unmarshal([]byte(deps), &t.DependencyTaskIDs); err != nil {
		return nil, err
	}
	return &t, nil
}
func loopAt(ctx context.Context, db *sql.DB, id string) (*core.LoopConfig, error) {
	var loop core.LoopConfig
	var snapshot string
	err := db.QueryRowContext(ctx, `SELECT l.criteria,l.max_rounds,COALESCE(w.workflow_json,''),COALESCE(r.loop_id,''),COALESCE(r.iteration,0) FROM task_loops l LEFT JOIN task_loop_workflows w ON w.task_id=l.task_id LEFT JOIN loop_job_runs r ON r.task_id=l.task_id WHERE l.task_id=?`, id).Scan(&loop.Criteria, &loop.MaxRounds, &snapshot, &loop.JobID, &loop.Iteration)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if snapshot != "" {
		var w core.Workflow
		if err := json.Unmarshal([]byte(snapshot), &w); err != nil {
			return nil, fmt.Errorf("invalid loop workflow snapshot: %w", err)
		}
		loop.Workflow, loop.WorkflowID = &w, w.ID
	}
	return &loop, nil
}

// TaskAssignerName returns only the current display name of the real parent task's
// owner, not its brief, private settings or a possibly reassigned project default.
func (s *Store) TaskAssignerName(ctx context.Context, taskID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT e.name FROM tasks c JOIN tasks p ON p.id=c.parent_id AND p.project_id=c.project_id JOIN employees e ON e.id=p.assigned_employee_id WHERE c.id=?`, taskID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// GetTaskIdentity reads only the owner and access fields for memory, history and skill tools.
func (s *Store) GetTaskIdentity(ctx context.Context, id string) (*core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var t core.Task
	var ro int
	err := s.db.QueryRowContext(ctx, `SELECT id,project_id,assigned_employee_id,conversation_id,read_only,kind FROM tasks WHERE id=?`, id).Scan(&t.ID, &t.ProjectID, &t.AssignedEmployeeID, &t.ConversationID, &ro, &t.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.ReadOnly = ro != 0
	return &t, nil
}

// ListActiveSiblingScopes preserves ListSubtasks ordering; the caller excludes dependencies before limiting.
func (s *Store) ListActiveSiblingScopes(ctx context.Context, parentID string) ([]core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,assigned_employee_id,status,read_only FROM tasks WHERE parent_id=? AND status IN ('pending','running') ORDER BY created_at,id`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Task
	for rows.Next() {
		var t core.Task
		var ro int
		if err := rows.Scan(&t.ID, &t.Title, &t.AssignedEmployeeID, &t.Status, &ro); err != nil {
			return nil, err
		}
		t.ReadOnly = ro != 0
		out = append(out, t)
	}
	return out, rows.Err()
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
	if t.Loop, err = loopAt(ctx, s.db, t.ID); err != nil {
		return nil, err
	}
	if t.Control, err = controlAt(ctx, s.db, t.ID); err != nil {
		return nil, err
	}
	if t.Attachments, err = taskAttachmentsAt(ctx, s.db, t.ID); err != nil {
		return nil, err
	}
	h, err := scanHandoff(s.db.QueryRowContext(ctx, `SELECT `+handoffColumns+` FROM handoffs WHERE task_id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	t.Handoff = h
	return t, nil
}

const handoffColumns = `task_id,source_employee_id,commit_sha,summary,headline,api_spec,changed_files_json,test_evidence,unresolved_issues,revision,created_at`

func scanHandoff(row scanner) (*core.HandoffContract, error) {
	var h core.HandoffContract
	var files string
	if err := row.Scan(&h.SourceTaskID, &h.SourceEmployeeID, &h.CommitSHA, &h.Summary, &h.Headline, &h.APISpec, &files, &h.TestEvidence, &h.UnresolvedIssues, &h.Revision, &h.CreatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(files), &h.ChangedFiles); err != nil {
		return nil, err
	}
	return &h, nil
}

// TaskHandoffs loads the current handoffs of many tasks in bounded batches (the
// same rows GetTask attaches one at a time). Tasks without a handoff are absent.
func (s *Store) TaskHandoffs(ctx context.Context, ids []string) (map[string]*core.HandoffContract, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.taskHandoffs(ctx, ids)
}

func (s *Store) taskHandoffs(ctx context.Context, ids []string) (map[string]*core.HandoffContract, error) {
	out := make(map[string]*core.HandoffContract, len(ids))
	const batch = 500 // far below SQLite's bound-parameter limit
	for start := 0; start < len(ids); start += batch {
		chunk := ids[start:min(start+batch, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT `+handoffColumns+` FROM handoffs WHERE task_id IN (?`+strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			h, err := scanHandoff(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[h.SourceTaskID] = h
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
func (s *Store) listTasks(ctx context.Context, where string, args ...any) ([]core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listTasksLocked(ctx, where, args...)
}

func (s *Store) listTasksLocked(ctx context.Context, where string, args ...any) ([]core.Task, error) {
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
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(list) > 0 {
		err = s.fillListedTasks(ctx, list, where, args...)
	}
	return list, err
}
func (s *Store) ListTasksByProject(ctx context.Context, id string) ([]core.Task, error) {
	return s.listTasks(ctx, `project_id=?`, id)
}
func (s *Store) ListConversationTasks(ctx context.Context, projectID, conversationID string) ([]core.Task, error) {
	where, args := historyScope(projectID, conversationID)
	return s.listTasks(ctx, where, args...)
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
	_, err := s.db.ExecContext(ctx, `UPDATE tasks SET status=?,updated_at=? WHERE id=? AND status IN ('pending','running') AND status<>?`, status, time.Now().UTC(), id, status)
	return err
}
func validateHandoff(h *core.HandoffContract) error {
	if len(h.Summary) > 8192 || utf8.RuneCountInString(h.Headline) > 120 || strings.ContainsAny(h.Headline, "\r\n") || len(h.APISpec) > 4096 || len(h.TestEvidence) > 2048 || len(h.UnresolvedIssues) > 2048 || len(h.ChangedFiles) > 64 || len(h.CommitSHA) > 128 {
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
	_, err = tx.ExecContext(ctx, `INSERT INTO handoffs(task_id,source_employee_id,commit_sha,summary,headline,api_spec,changed_files_json,test_evidence,unresolved_issues,revision,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(task_id) DO UPDATE SET source_employee_id=excluded.source_employee_id,commit_sha=excluded.commit_sha,summary=excluded.summary,headline=excluded.headline,api_spec=excluded.api_spec,changed_files_json=excluded.changed_files_json,test_evidence=excluded.test_evidence,unresolved_issues=excluded.unresolved_issues,revision=excluded.revision,created_at=excluded.created_at`, h.SourceTaskID, h.SourceEmployeeID, h.CommitSHA, h.Summary, h.Headline, h.APISpec, string(files), h.TestEvidence, h.UnresolvedIssues, h.Revision, h.CreatedAt)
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

// PreRunFailure is selected at the failing operation. Only these fixed pairs
// cross the persistence boundary; error text and workspace data never do.
type PreRunFailure uint8

const (
	PreRunUnknown PreRunFailure = iota
	PreRunProjectRead
	PreRunProjectMissing
	PreRunMemberRead
	PreRunMemberMissing
	PreRunMemberDisabled
	PreRunModelResolve
	PreRunModelMissing
	PreRunWorkspaceTarget
	PreRunWorkspacePrepare
	PreRunWorkspaceOffline
)

func (f PreRunFailure) fields() map[string]string {
	pairs := [...]struct{ stage, reason string }{
		PreRunUnknown:          {"unknown", "unknown"},
		PreRunProjectRead:      {"project", "read_failed"},
		PreRunProjectMissing:   {"project", "not_found"},
		PreRunMemberRead:       {"member", "read_failed"},
		PreRunMemberMissing:    {"member", "not_found"},
		PreRunMemberDisabled:   {"member", "disabled"},
		PreRunModelResolve:     {"model", "resolve_failed"},
		PreRunModelMissing:     {"model", "not_configured"},
		PreRunWorkspaceTarget:  {"workspace", "target_check_failed"},
		PreRunWorkspacePrepare: {"workspace", "prepare_failed"},
		PreRunWorkspaceOffline: {"workspace", "ssh_offline"},
	}
	if int(f) >= len(pairs) {
		f = PreRunUnknown
	}
	return map[string]string{"stage": pairs[f].stage, "reason": pairs[f].reason}
}

// FinalizeStartupFailure records a failure that escaped the attempt. runID, when
// non-empty, is the attempt's own Run; it is closed only if still unfinished.
func (s *Store) FinalizeStartupFailure(ctx context.Context, taskID, runID, summary string, h *core.HandoffContract, cause PreRunFailure) error {
	return s.finalizeTask(ctx, taskID, runID, core.TaskFailed, core.RunFailed, summary, "", h, "", nil, &cause, "", nil)
}

// FinalizeTask commits the task, run and output together; terminal tasks are never rewritten.
func (s *Store) FinalizeTask(ctx context.Context, taskID, runID string, status core.TaskStatus, runStatus core.RunStatus, summary, errMsg string, h *core.HandoffContract) error {
	return s.finalizeTask(ctx, taskID, runID, status, runStatus, summary, errMsg, h, "", nil, nil, "", nil)
}

// FinalizeTaskWithReply preserves the authoritative final assistant text in the
// same terminal event transaction; bounded handoff summaries remain unchanged.
func (s *Store) FinalizeTaskWithReply(ctx context.Context, taskID, runID string, status core.TaskStatus, runStatus core.RunStatus, summary, errMsg string, h *core.HandoffContract, reply string, failures ...*core.PiFailure) error {
	var failure *core.PiFailure
	if len(failures) > 0 {
		failure = failures[0]
	}
	return s.finalizeTask(ctx, taskID, runID, status, runStatus, summary, errMsg, h, reply, failure, nil, "", nil)
}

// FinalizeTaskWithUnconfirmedReply preserves an exact observed assistant
// message in a separate field. It must never act as a completed dependency.
func (s *Store) FinalizeTaskWithUnconfirmedReply(ctx context.Context, taskID, runID, summary, errMsg string, h *core.HandoffContract, captured string, failure *core.PiFailure) error {
	if runID == "" || strings.TrimSpace(captured) == "" || len(captured) > 8<<20 ||
		!failure.UnconfirmedCompletion() {
		return errors.New("invalid unconfirmed Pi completion")
	}
	return s.finalizeTask(ctx, taskID, runID, core.TaskInterrupted, core.RunFailed, summary, errMsg, h, "", failure, nil, captured, nil)
}

func (s *Store) finalizeTask(ctx context.Context, taskID, runID string, status core.TaskStatus, runStatus core.RunStatus, summary, errMsg string, h *core.HandoffContract, reply string, failure *core.PiFailure, startup *PreRunFailure, captured string, version *DeliveryVersion) error {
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
	// The first committed decision wins, including a stop racing a model error.
	if status == core.TaskCompleted || status == core.TaskFailed || captured != "" {
		control, err := controlAt(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if control.UserInterrupted {
			if status == core.TaskFailed || captured != "" {
				summary = "Cancelled before a verified result. Inspect the workspace before continuing."
			}
			startup, captured = nil, ""
			status = core.TaskCancelled
			runStatus = core.RunAborted
			errMsg = "user_interrupted"
			summary = BoundText("[WIP; unverified streaming preview]\n"+summary, 8192)
			if h != nil {
				h.Summary = summary
				h.Headline = ""
				h.UnresolvedIssues = "User interrupted; work is unverified."
			}
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,result_summary=?,updated_at=? WHERE id=? AND status IN ('pending','running')`, status, summary, now, taskID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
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
	if n == 0 {
		// The task may already be cancelled, but its process can finish later.
		// Preserve that terminal decision while closing only this unfinished Run.
		return tx.Commit()
	}
	if h != nil {
		h.SourceTaskID = taskID
		if err = saveHandoffTx(ctx, tx, h); err != nil {
			return err
		}
	}
	if version != nil && h != nil {
		version.HandoffRevision = h.Revision
		if err = saveDeliveryVersion(ctx, tx, taskID, runID, *version, now); err != nil {
			return err
		}
	}
	output := map[string]any{"status": status, "summary": summary}
	if startup != nil {
		// An empty event run_id alone does not prove there was no earlier Run
		// (e.g. a Leader can yield before preparation of its next attempt).
		var hasRun bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE task_id=?)`, taskID).Scan(&hasRun); err != nil {
			return err
		}
		if !hasRun {
			output["pre_run_failure"] = startup.fields()
		}
	}
	if status == core.TaskFailed && runStatus == core.RunFailed && failure != nil {
		output["pi_failure"] = failure
	}
	if status == core.TaskInterrupted && runStatus == core.RunFailed && captured != "" {
		output["outcome"] = "completion_unconfirmed"
		output["captured_reply"] = captured
		output["pi_failure"] = failure
	}
	// User interruption wins above. Never present an unverified/failed run as a
	// complete reply, even if FinalResult arrived immediately before cancellation.
	if runStatus == core.RunSettled && (status == core.TaskCompleted || status == core.TaskFailed) && reply != "" {
		output["reply"] = reply
		if status == core.TaskCompleted {
			if reports := steerReportStates(ctx, tx, taskID, runID, reply); len(reports) > 0 {
				output["steer_reports"] = reports
			}
		}
	}
	payload, err := json.Marshal(output)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, taskID, runID, "task_"+string(status), string(payload), now); err != nil {
		return err
	}
	return s.commitEvents(ctx, tx, taskID)
}
func (s *Store) RecoverInterruptedRuns(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The applying cursor denotes the first uncertain file. Never replay a
	// publication after restart; keep its protected refs and execution fence.
	if _, err = tx.ExecContext(ctx, `UPDATE restore_operations SET state=CASE WHEN state='applying' THEN 'needs_reconciliation' ELSE 'rejected' END,reason='engine_restarted' WHERE state IN ('preparing','prepared','applying')`); err != nil {
		return err
	}
	if err = s.recoverRemoteExecutions(ctx, tx); err != nil {
		return err
	}
	now := time.Now().UTC()
	if err = checkPendingPlans(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET status='aborted',exit_code=130,error_message='engine restarted; run interrupted',finished_at=? WHERE finished_at IS NULL AND id NOT IN (SELECT run_id FROM remote_executions WHERE state='unknown')`, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='interrupted',result_summary=CASE WHEN result_summary='' THEN 'Engine restarted before task finished; inspect workspace before retry.' ELSE result_summary END,updated_at=? WHERE status IN ('pending','running') AND id NOT IN (SELECT root_task_id FROM task_plan_drafts WHERE state='awaiting_confirmation') AND id NOT IN (SELECT task_id FROM remote_executions WHERE state='unknown')`, now); err != nil {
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
	return s.ListConversationEvents(ctx, projectID, "", afterID, limit)
}

func (s *Store) ListConversationEvents(ctx context.Context, projectID, conversationID string, afterID int64, limit int) ([]core.Event, error) {
	if projectID == "" {
		return nil, errors.New("project_id required")
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	where, args := historyScope(projectID, conversationID)
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where+` AND e.id>? ORDER BY e.id LIMIT ?`, append(args, afterID, limit)...)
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

// LatestEventIDForProject fixes a replay boundary while new events keep arriving.
func (s *Store) LatestEventIDForProject(ctx context.Context, projectID string) (int64, error) {
	return s.LatestConversationEventID(ctx, projectID, "")
}

func (s *Store) LatestConversationEventID(ctx context.Context, projectID, conversationID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var id int64
	where, args := historyScope(projectID, conversationID)
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(e.id),0) FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where, args...).Scan(&id)
	return id, err
}

// TurnChange is one direct child's persisted delivery file list for a turn summary.
type TurnChange struct {
	TaskID       string   `json:"task_id"`
	EmployeeID   string   `json:"employee_id"`
	Title        string   `json:"title"`
	Status       string   `json:"status"`
	Kind         string   `json:"kind,omitempty"`
	Revision     int      `json:"revision"`
	ChangedFiles []string `json:"changed_files"`
	Observed     bool     `json:"observed"`
	Shell        bool     `json:"shell"`
}

// TurnChanges returns at most 32 direct children with their persisted handoff files.
// It reads durable deliveries only; current Git state is never presented as history.
func (s *Store) TurnChanges(ctx context.Context, parentID string) ([]TurnChange, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.assigned_employee_id,t.title,t.status,t.kind,COALESCE(h.revision,0),COALESCE(h.changed_files_json,'[]'),COALESCE(h.test_evidence,'') FROM tasks t LEFT JOIN handoffs h ON h.task_id=t.id WHERE t.parent_id=? ORDER BY t.created_at,t.id LIMIT 32`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TurnChange{}
	for rows.Next() {
		var c TurnChange
		var files, evidence string
		if err = rows.Scan(&c.TaskID, &c.EmployeeID, &c.Title, &c.Status, &c.Kind, &c.Revision, &files, &evidence); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(files), &c.ChangedFiles); err != nil {
			return nil, err
		}
		if c.ChangedFiles == nil {
			c.ChangedFiles = []string{}
		}
		c.Observed = strings.HasPrefix(evidence, "Engine observed")
		c.Shell = strings.Contains(evidence, "any file effects from shell are not tracked")
		out = append(out, c)
	}
	return out, rows.Err()
}

// LatestContextUsage returns the most recent task snapshot, including idle manual
// compaction events (which deliberately have no Run). It is not turn accounting.
func (s *Store) LatestContextUsage(ctx context.Context, taskID string) (json.RawMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM events WHERE task_id=? AND type='context_usage' ORDER BY id DESC LIMIT 1`, taskID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return json.RawMessage(payload), err
}

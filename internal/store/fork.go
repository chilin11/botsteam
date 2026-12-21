package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"botsteam/internal/core"
)

var (
	ErrForkInvalid   = errors.New("invalid fork anchor or request ID")
	ErrForkNotFound  = errors.New("fork source or anchor not found")
	ErrForkNotSingle = errors.New("only a completed single-Bot chat can be branched")
	ErrForkBusy      = errors.New("source conversation is still active")
	ErrForkContext   = errors.New("exact context at this assistant reply is unavailable")
	ErrForkConflict  = errors.New("request ID has already been used for another reply")
)

// MigrateFork installs private anchor and branch metadata, without backfilling
// unverifiable legacy message-to-session matches. Call from Store.migrate.
func (s *Store) MigrateFork() error {
	_, err := s.db.Exec(`
 CREATE TABLE IF NOT EXISTS fork_message_anchors (
  event_id INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  session_directory TEXT NOT NULL, session_id TEXT NOT NULL,
  digest TEXT NOT NULL, entry_id TEXT NOT NULL DEFAULT ''
 );
 CREATE TABLE IF NOT EXISTS fork_history_tasks (
  task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE
 );
 CREATE TABLE IF NOT EXISTS conversation_forks (
  conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  employee_id TEXT NOT NULL, source_task_id TEXT NOT NULL, source_event_id INTEGER NOT NULL,
  source_conversation_id TEXT NOT NULL, request_id TEXT NOT NULL,
  seed_directory TEXT NOT NULL, seed_session_id TEXT NOT NULL, seed_sha256 TEXT NOT NULL,
  UNIQUE(source_task_id,request_id)
 );`)
	return err
}

type ForkAnchor struct{ Directory, SessionID, Digest, EntryID string }

type ForkOrigin struct {
	TaskID         string `json:"task_id"`
	EventID        int64  `json:"event_id"`
	ConversationID string `json:"conversation_id,omitempty"`
}

type ForkResult struct {
	ConversationID string     `json:"conversation_id"`
	ProjectID      string     `json:"project_id"`
	EmployeeID     string     `json:"employee_id"`
	Source         ForkOrigin `json:"source"`
}

type ForkCandidate struct {
	Task   core.Task
	Event  core.Event
	Anchor ForkAnchor
	Tasks  []string // entire source conversation, not only the copied portion
}

type ForkCommit struct {
	SourceTaskID, RequestID, ConversationID  string
	EventID                                  int64
	SourceAnchor                             ForkAnchor
	EntryID                                  string
	SeedDirectory, SeedSessionID, SeedSHA256 string
	Body                                     string
	Model                                    *core.ModelSelection // from the exact Pi entry when no frozen preference exists
}

type ForkSeedRef struct {
	Directory, SessionID, SHA256, EmployeeID string
}

// RecordForkAssistantEnd persists the visible boundary and its private Pi
// witness together. The fingerprint is never included in the event payload.
func (s *Store) RecordForkAssistantEnd(ctx context.Context, taskID, runID, payload string, a ForkAnchor) (*core.Event, error) {
	if taskID == "" || runID == "" || len(a.Digest) != 64 || a.Directory == "" || a.SessionID == "" {
		return nil, ErrForkInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,'assistant_message_end',?,?)`, taskID, runID, payload, now)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fork_message_anchors(event_id,session_directory,session_id,digest,entry_id) VALUES(?,?,?,?,?)`, id, a.Directory, a.SessionID, a.Digest, a.EntryID); err != nil {
		return nil, err
	}
	if err = s.commitEvents(ctx, tx, taskID); err != nil {
		return nil, err
	}
	return &core.Event{ID: id, TaskID: taskID, RunID: runID, Type: "assistant_message_end", Payload: payload, CreatedAt: now}, nil
}

func ValidForkRequest(task string, event int64, request string) bool {
	if task == "" || len(task) > 128 || event <= 0 || request == "" || len(request) > 128 {
		return false
	}
	for _, c := range request {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func forkReplay(ctx context.Context, q attachmentQuerier, task string, event int64, request string) (*ForkResult, error) {
	out := &ForkResult{Source: ForkOrigin{TaskID: task}}
	err := q.QueryRowContext(ctx, `SELECT f.conversation_id,c.project_id,f.employee_id,f.source_event_id,f.source_conversation_id FROM conversation_forks f JOIN conversations c ON c.id=f.conversation_id WHERE f.source_task_id=? AND f.request_id=?`, task, request).Scan(&out.ConversationID, &out.ProjectID, &out.EmployeeID, &out.Source.EventID, &out.Source.ConversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil && out.Source.EventID != event {
		return nil, ErrForkConflict
	}
	return out, err
}

func (s *Store) InspectFork(ctx context.Context, task string, event int64, request string) (*ForkCandidate, *ForkResult, error) {
	if !ValidForkRequest(task, event, request) {
		return nil, nil, ErrForkInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	if previous, err := forkReplay(ctx, tx, task, event, request); previous != nil || err != nil {
		return nil, previous, err
	}
	c, err := forkCandidate(ctx, tx, task, event)
	return c, nil, err
}

func forkScope(t core.Task) (string, []any) {
	if t.ConversationID != "" {
		return `t.project_id=? AND t.conversation_id=?`, []any{t.ProjectID, t.ConversationID}
	}
	return `t.project_id=? AND t.conversation_id='' AND t.channel='direct' AND t.assigned_employee_id=?`, []any{t.ProjectID, t.AssignedEmployeeID}
}

func forkCandidate(ctx context.Context, tx *sql.Tx, task string, event int64) (*ForkCandidate, error) {
	c := &ForkCandidate{Task: core.Task{ID: task}, Event: core.Event{ID: event, TaskID: task}}
	t := &c.Task
	err := tx.QueryRowContext(ctx, `SELECT project_id,conversation_id,channel,assigned_employee_id,mode,parent_id,kind,status,title,created_at FROM tasks WHERE id=?`, task).Scan(&t.ProjectID, &t.ConversationID, &t.Channel, &t.AssignedEmployeeID, &t.Mode, &t.ParentID, &t.Kind, &t.Status, &t.Title, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrForkNotFound
	}
	if err != nil {
		return nil, err
	}
	if t.ParentID != "" || t.Kind != "" || t.Mode != core.ModeDirect || (t.Channel != core.ChannelProject && t.Channel != core.ChannelDirect) || (t.Channel == core.ChannelProject && t.ConversationID == "") {
		return nil, ErrForkNotSingle
	}
	where, args := forkScope(*t)
	scope := `WITH scoped(id) AS (SELECT t.id FROM tasks t WHERE ` + where + `) `
	check := func(expr string) (bool, error) {
		var v bool
		err := tx.QueryRowContext(ctx, scope+`SELECT EXISTS(`+expr+`)`, args...).Scan(&v)
		return v, err
	}
	bad, err := check(`SELECT 1 FROM tasks t WHERE t.id IN (SELECT id FROM scoped) AND (t.mode<>'direct' OR t.parent_id<>'' OR t.kind<>'' OR t.assigned_employee_id<>(SELECT assigned_employee_id FROM tasks WHERE id IN (SELECT id FROM scoped) LIMIT 1))
 UNION ALL SELECT 1 FROM tasks WHERE parent_id IN (SELECT id FROM scoped)
 UNION ALL SELECT 1 FROM task_loops WHERE task_id IN (SELECT id FROM scoped)
 UNION ALL SELECT 1 FROM events WHERE task_id IN (SELECT id FROM scoped) AND type IN ('team_plan','acp_plan')`)
	if err != nil {
		return nil, err
	}
	if bad {
		return nil, ErrForkNotSingle
	}
	if t.ConversationID != "" {
		var loop bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM loop_jobs WHERE conversation_id=?)`, t.ConversationID).Scan(&loop); err != nil {
			return nil, err
		}
		if loop {
			return nil, ErrForkNotSingle
		}
	}
	busy, err := check(`SELECT 1 FROM tasks WHERE id IN (SELECT id FROM scoped) AND status NOT IN ('completed','failed','cancelled','interrupted')
 UNION ALL SELECT 1 FROM runs WHERE task_id IN (SELECT id FROM scoped) AND (finished_at IS NULL OR finished_at='')
 UNION ALL SELECT 1 FROM remote_executions WHERE task_id IN (SELECT id FROM scoped) AND state<>'cleaned'`)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrForkBusy
	}
	if t.Status != core.TaskCompleted {
		return nil, ErrForkNotSingle
	}
	var runStatus, runEmployee string
	var originStart sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT e.run_id,e.type,e.payload,e.created_at,COALESCE(r.status,''),COALESCE(r.employee_id,''),r.finished_at
 FROM events e LEFT JOIN runs r ON r.id=e.run_id AND r.task_id=e.task_id WHERE e.id=? AND e.task_id=?`, event, task).Scan(&c.Event.RunID, &c.Event.Type, &c.Event.Payload, &c.Event.CreatedAt, &runStatus, &runEmployee, &originStart)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrForkNotFound
	}
	if err != nil {
		return nil, err
	}
	var index struct {
		Index int `json:"index"`
	}
	if c.Event.Type != "assistant_message_end" || c.Event.RunID == "" || json.Unmarshal([]byte(c.Event.Payload), &index) != nil || index.Index <= 0 {
		return nil, ErrForkInvalid
	}
	// A projection has a fresh presentation RunID, not a real execution row.
	if runStatus != "" || runEmployee != "" {
		if runStatus != string(core.RunSettled) || runEmployee != t.AssignedEmployeeID || !originStart.Valid {
			return nil, ErrForkNotSingle
		}
	} else {
		var projection bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fork_history_tasks WHERE task_id=?)`, task).Scan(&projection); err != nil {
			return nil, err
		}
		if !projection {
			return nil, ErrForkContext
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT session_directory,session_id,digest,entry_id FROM fork_message_anchors WHERE event_id=?`, event).Scan(&c.Anchor.Directory, &c.Anchor.SessionID, &c.Anchor.Digest, &c.Anchor.EntryID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrForkContext
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, scope+`SELECT id FROM scoped LIMIT 10001`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		c.Tasks = append(c.Tasks, id)
	}
	if len(c.Tasks) > 10000 {
		return nil, ErrForkContext
	}
	return c, rows.Err()
}

func (s *Store) ForkSeed(ctx context.Context, project, conversation string) (*ForkSeedRef, error) {
	if conversation == "" {
		return nil, nil
	}
	var out ForkSeedRef
	err := s.db.QueryRowContext(ctx, `SELECT f.seed_directory,f.seed_session_id,f.seed_sha256,f.employee_id FROM conversation_forks f JOIN conversations c ON c.id=f.conversation_id WHERE c.id=? AND c.project_id=?`, conversation, project).Scan(&out.Directory, &out.SessionID, &out.SHA256, &out.EmployeeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &out, err
}

// ValidateForkTaskTx is the task-admission backstop. Call after a conversation
// has been bound; a branch is not eligible for a different Bot, team or Loop.
func ValidateForkTaskTx(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	if t.ConversationID == "" {
		return nil
	}
	var employee string
	err := tx.QueryRowContext(ctx, `SELECT employee_id FROM conversation_forks WHERE conversation_id=?`, t.ConversationID).Scan(&employee)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if t.ParentID != "" || t.Mode != core.ModeDirect || t.Kind != "" || t.Loop != nil || t.Channel != core.ChannelProject || t.AssignedEmployeeID != employee || t.ReadOnly {
		return ErrForkNotSingle
	}
	return nil
}

func boundForkBody(body string) bool {
	return strings.TrimSpace(body) != "" && len(body) <= maxForkProjection
}

// directorylessForkScope permits only explicit, owner-bound branch threads.
func directorylessForkScope(ctx context.Context, q attachmentQuerier, project, conversation, employee string) bool {
	if conversation == "" {
		return false
	}
	var ok bool
	return q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_forks f JOIN conversations c ON c.id=f.conversation_id WHERE c.id=? AND c.project_id=? AND f.employee_id=?)`, conversation, project, employee).Scan(&ok) == nil && ok
}

func directorylessTaskTx(ctx context.Context, tx *sql.Tx, t *core.Task, p *core.Project) bool {
	if t.Mode != core.ModeDirect || t.AssignedEmployeeID != p.DefaultEmployeeID || t.ParentID != "" {
		return false
	}
	return t.Channel == core.ChannelDirect && t.ConversationID == "" || t.Channel == core.ChannelProject && directorylessForkScope(ctx, tx, t.ProjectID, t.ConversationID, t.AssignedEmployeeID)
}

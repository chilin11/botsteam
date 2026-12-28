package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

const insertEventSQL = `INSERT INTO events (task_id, run_id, type, payload, created_at) VALUES (?, ?, ?, ?, ?)`

func (s *Store) RecordEvent(ctx context.Context, taskID, runID, eventType, payload string) (*core.Event, error) {
	return s.recordEvent(ctx, taskID, runID, eventType, payload, time.Time{})
}

// Acquire before the database operation, measure through commit/rollback,
// then release before recording the sample or notifying SSE subscribers.
func (s *Store) beginEventWrite(ctx context.Context, rows int) func(string, error) {
	started := time.Now()
	s.mu.Lock()
	acquired := time.Now()
	return func(project string, err error) {
		transaction := time.Since(acquired)
		s.mu.Unlock()
		ObserveEventWrite(ctx, acquired.Sub(started), transaction, rows, err != nil)
		if err == nil && project != "" {
			s.wake.notify(project)
		}
	}
}

func (s *Store) recordEvent(ctx context.Context, taskID, runID, eventType, payload string, at time.Time) (event *core.Event, err error) {
	var committedProject string
	finish := s.beginEventWrite(ctx, 1)
	defer func() { finish(committedProject, err) }()
	project, err := eventProject(ctx, s.db, taskID)
	if err != nil {
		return nil, err
	}
	now := at.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, insertEventSQL, taskID, runID, eventType, payload, now)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.Join(errors.New("event not inserted"), err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	committedProject = project
	return &core.Event{
		ID:        id,
		TaskID:    taskID,
		RunID:     runID,
		Type:      eventType,
		Payload:   payload,
		CreatedAt: now,
	}, nil
}

func (s *Store) ListEvents(ctx context.Context, taskID string, afterID int64, limit int) ([]core.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var sb strings.Builder
	sb.WriteString("SELECT id, task_id, run_id, type, payload, created_at FROM events WHERE id > ?")
	args := []any{afterID}

	if taskID != "" {
		sb.WriteString(" AND task_id = ?")
		args = append(args, taskID)
	}
	sb.WriteString(" ORDER BY id ASC LIMIT ?")
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Event
	for rows.Next() {
		var ev core.Event
		if err := rows.Scan(&ev.ID, &ev.TaskID, &ev.RunID, &ev.Type, &ev.Payload, &ev.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, ev)
	}
	return list, rows.Err()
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

// Checklist updates replace the whole list. A coordinator can resume the same
// task in another Run, so read by task, never by conversation or employee.
func (s *Store) OpenChecklist(ctx context.Context, taskID string, afterFallback bool) ([]int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT payload FROM events WHERE task_id=?1 AND type='todo_update'`
	if afterFallback {
		// ACP plans share the UI event but are not Pi's todo_write contract.
		query += ` AND id > (SELECT max(id) FROM events WHERE task_id=?1 AND type='model_fallback')`
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT coalesce((`+query+` ORDER BY id DESC LIMIT 1),'')`, taskID).Scan(&raw)
	if err != nil || raw == "" {
		return nil, err
	}
	var list struct {
		Todos []struct{ Status string } `json:"todos"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	var open []int
	for i, item := range list.Todos {
		if item.Status == "pending" || item.Status == "in_progress" {
			open = append(open, i+1)
		}
	}
	return open, nil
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

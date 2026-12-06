package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"botsteam/internal/core"
)

// SteerMessage is a user instruction owned by exactly one root task.
type SteerMessage struct {
	ID, TaskID, Message, Status, RunID string
}

// SteerRecipient identifies a distinct child queue entry and its assigned task.
type SteerRecipient struct {
	ID, TaskID, EmployeeID string
}

func (s *Store) GetSteer(ctx context.Context, id string) (*SteerMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var m SteerMessage
	err := s.db.QueryRowContext(ctx, `SELECT id,task_id,message,status,run_id FROM steer_messages WHERE id=?`, id).Scan(&m.ID, &m.TaskID, &m.Message, &m.Status, &m.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &m, err
}

// DeliveredSteerContext restores only this task's confirmed user instructions
// when a native coordinator loses its own history. Never truncate a decision.
func (s *Store) DeliveredSteerContext(ctx context.Context, taskID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT message FROM steer_messages WHERE task_id=? AND status='delivered' ORDER BY created_at,id LIMIT 65`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []string
	used := 0
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		used += len(text)
		if len(messages) == 64 || used > 64<<10 {
			return nil, errors.New("cannot safely restore all prior user corrections after loss of coordinator history")
		}
		messages = append(messages, text)
	}
	return messages, rows.Err()
}

// RunBelongsToTask reports whether runID is a recorded Run of taskID.
func (s *Store) RunBelongsToTask(ctx context.Context, runID, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE id=? AND task_id=?`, runID, taskID).Scan(&n)
	return n > 0, err
}

func steerEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, kind, id, message string) (*core.Event, error) {
	payload := map[string]string{"id": id}
	if kind == "steer_queued" {
		payload["message"] = message
	}
	return insertSteerEventTx(ctx, tx, taskID, runID, kind, payload)
}

func insertSteerEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, kind string, payload map[string]string) (*core.Event, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, taskID, runID, kind, string(raw), now)
	if err != nil {
		return nil, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &core.Event{ID: seq, TaskID: taskID, RunID: runID, Type: kind, Payload: string(raw), CreatedAt: now}, nil
}

// steerStatusEventTx routes child status updates to the owning root task.
func steerStatusEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, id, status string) (*core.Event, error) {
	var rootID, rootTaskID, recipientTaskID, employeeID string
	err := tx.QueryRowContext(ctx, `SELECT r.root_steer_id, root.task_id, r.task_id, r.employee_id
		FROM steer_recipients r JOIN steer_messages root ON root.id=r.root_steer_id
		WHERE r.child_steer_id=? AND r.task_id=?`, id, taskID).Scan(&rootID, &rootTaskID, &recipientTaskID, &employeeID)
	if errors.Is(err, sql.ErrNoRows) {
		return steerEventTx(ctx, tx, taskID, runID, "steer_"+status, id, "")
	}
	if err != nil {
		return nil, err
	}
	return insertSteerEventTx(ctx, tx, rootTaskID, runID, "steer_recipient_"+status, map[string]string{
		"id": rootID, "recipient_task_id": recipientTaskID, "employee_id": employeeID, "recipient_steer_id": id,
	})
}

// QueueSteerFanout queues the root instruction and all recipient copies atomically.
func (s *Store) QueueSteerFanout(ctx context.Context, rootSteerID, rootTaskID, rootRunID, message string, recipients []SteerRecipient) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status, parent string
	if err = tx.QueryRowContext(ctx, `SELECT status,parent_id FROM tasks WHERE id=?`, rootTaskID).Scan(&status, &parent); err != nil {
		return nil, err
	}
	if parent != "" || (status != "pending" && status != "running") {
		return nil, errors.New("the root task is no longer running")
	}
	if rootSteerID == "" {
		return nil, errors.New("empty steer ID")
	}
	checkCapacity := func(taskID string) error {
		var count int
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`, taskID).Scan(&count); e != nil {
			return e
		}
		if count >= 20 {
			return errors.New("too many pending steering messages")
		}
		return nil
	}
	if err = checkCapacity(rootTaskID); err != nil {
		return nil, err
	}
	ids, tasks := map[string]bool{rootSteerID: true}, map[string]bool{}
	for _, r := range recipients {
		if r.ID == "" || r.TaskID == "" || r.EmployeeID == "" || ids[r.ID] || tasks[r.TaskID] {
			return nil, errors.New("invalid or duplicate steer recipient")
		}
		ids[r.ID], tasks[r.TaskID] = true, true
		var count int
		err = tx.QueryRowContext(ctx, `WITH RECURSIVE descendants(id) AS (
			SELECT id FROM tasks WHERE parent_id=? AND id<>?
			UNION SELECT t.id FROM tasks t JOIN descendants d ON t.parent_id=d.id WHERE t.id<>?
		) SELECT count(*) FROM tasks WHERE id=? AND id IN (SELECT id FROM descendants)
			AND assigned_employee_id=? AND status IN ('pending','running')`, rootTaskID, rootTaskID, rootTaskID, r.TaskID, r.EmployeeID).Scan(&count)
		if err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, errors.New("steer recipient is not an active descendant assigned to employee")
		}
		if err = checkCapacity(r.TaskID); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	insert := func(id, taskID string) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES(?,?,?,'queued',?,?)`, id, taskID, message, now, now)
		return e
	}
	if err = insert(rootSteerID, rootTaskID); err != nil {
		return nil, err
	}
	ev, err := steerEventTx(ctx, tx, rootTaskID, rootRunID, "steer_queued", rootSteerID, message)
	if err != nil {
		return nil, err
	}
	events := []core.Event{*ev}
	for _, r := range recipients {
		if err = insert(r.ID, r.TaskID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO steer_recipients(root_steer_id,child_steer_id,task_id,employee_id) VALUES(?,?,?,?)`, rootSteerID, r.ID, r.TaskID, r.EmployeeID); err != nil {
			return nil, err
		}
		// This is only a snapshot for the queued event; ClaimSteer binds the
		// actual sending run later, and a queued message is not yet claimed.
		var childRunID string
		err = tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE task_id=? AND status IN ('starting','running') ORDER BY started_at DESC,id DESC LIMIT 1`, r.TaskID).Scan(&childRunID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ev, err = steerStatusEventTx(ctx, tx, r.TaskID, childRunID, r.ID, "queued")
		if err != nil {
			return nil, err
		}
		events = append(events, *ev)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

// QueueSteer atomically stores the instruction and its replayable chat event.
func (s *Store) QueueSteer(ctx context.Context, id, taskID, runID, message string) (*core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status, parent string
	if err = tx.QueryRowContext(ctx, `SELECT status,parent_id FROM tasks WHERE id=?`, taskID).Scan(&status, &parent); err != nil {
		return nil, err
	}
	if parent != "" || (status != "pending" && status != "running") {
		return nil, errors.New("the root task is no longer running")
	}
	var outstanding int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`, taskID).Scan(&outstanding); err != nil {
		return nil, err
	}
	if outstanding >= 20 {
		return nil, errors.New("too many pending steering messages")
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES(?,?,?,'queued',?,?)`, id, taskID, message, now, now); err != nil {
		return nil, err
	}
	ev, err := steerEventTx(ctx, tx, taskID, runID, "steer_queued", id, message)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return ev, nil
}

// ClaimSteer marks one queued message as sent before the RPC. A lost response is
// uncertain and must never be blindly retried within this process.
func (s *Store) ClaimSteer(ctx context.Context, taskID, runID string) (*SteerMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m := &SteerMessage{TaskID: taskID, RunID: runID}
	err = tx.QueryRowContext(ctx, `SELECT id,message FROM steer_messages WHERE task_id=? AND status='queued' ORDER BY created_at,id LIMIT 1`, taskID).Scan(&m.ID, &m.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE steer_messages SET status='sent',run_id=?,updated_at=? WHERE id=? AND status='queued'`, runID, time.Now().UTC(), m.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("steer claim conflict")
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	m.Status = "sent"
	return m, nil
}

// DeliverSteer accepts only a matching user-message boundary from the same Pi Run.
func (s *Store) DeliverSteer(ctx context.Context, taskID, runID, id, message string) (*core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE steer_messages SET status='delivered',updated_at=? WHERE id=? AND task_id=? AND run_id=? AND message=? AND status='sent'`, time.Now().UTC(), id, taskID, runID, message)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	ev, err := steerStatusEventTx(ctx, tx, taskID, runID, id, "delivered")
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return ev, nil
}

// FinishSteers is called after the event pump is drained. A clean Leader yield
// can requeue messages not observed by Pi; terminal/crash paths mark them
// unconfirmed instead and never silently replay them.
func (s *Store) FinishSteers(ctx context.Context, taskID, runID string, requeue, all bool) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query := `SELECT id,run_id FROM steer_messages WHERE task_id=? AND status='sent' AND run_id=?`
	args := []any{taskID, runID}
	if all {
		query = `SELECT id,run_id FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`
		args = []any{taskID}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	type item struct{ id, run string }
	var items []item
	for rows.Next() {
		var m item
		if err = rows.Scan(&m.id, &m.run); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var events []core.Event
	for _, m := range items {
		status := "failed"
		if requeue {
			status = "queued"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE steer_messages SET status=?,run_id='',updated_at=? WHERE id=?`, status, time.Now().UTC(), m.id); err != nil {
			return nil, err
		}
		if !requeue {
			ev, e := steerStatusEventTx(ctx, tx, taskID, m.run, m.id, "failed")
			if e != nil {
				return nil, e
			}
			events = append(events, *ev)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

// FailRecoveredSteers never replays messages across an application restart.
func (s *Store) FailRecoveredSteers(ctx context.Context) error {
	s.mu.RLock()
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT task_id FROM steer_messages WHERE status IN ('queued','sent')`)
	if err != nil {
		s.mu.RUnlock()
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = s.FinishSteers(ctx, id, "", false, true); err != nil {
			return err
		}
	}
	return nil
}

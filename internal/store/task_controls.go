package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrControlConflict = errors.New("task control changed; refresh before retrying")

func controlAt(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (*core.TaskControl, error) {
	c := &core.TaskControl{TaskID: id}
	err := db.QueryRowContext(ctx, `SELECT revision,user_interrupted,dispatch_paused,reason,blocked_by,retry_of,replacement_task_id FROM task_controls WHERE task_id=?`, id).Scan(&c.Revision, &c.UserInterrupted, &c.DispatchPaused, &c.Reason, &c.BlockedBy, &c.RetryOf, &c.ReplacementID)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	return c, err
}
func (s *Store) TaskControl(ctx context.Context, id string) (*core.TaskControl, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return controlAt(ctx, s.db, id)
}
func controlEvent(ctx context.Context, tx *sql.Tx, id, kind string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'',?,?,?)`, id, kind, string(raw), time.Now().UTC())
	return err
}

// InterruptControl and the parent's dispatch fence commit before cancellation.
// A completed task is never retrospectively marked as interrupted.
func (s *Store) InterruptControl(ctx context.Context, id, expectedRun, reason string) (*core.TaskControl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var affected []string
	c, err := interruptControlTx(ctx, tx, id, expectedRun, reason, &affected)
	if err != nil {
		return nil, err
	}
	if err = s.commitEvents(ctx, tx, affected...); err != nil {
		return nil, err
	}
	return c, nil
}

// InterruptControls commits a frozen stop snapshot atomically before any cleanup.
// The whole-target stop expects no particular Run.
func (s *Store) InterruptControls(ctx context.Context, taskIDs []string, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var affected []string
	for _, id := range taskIDs {
		if _, err = interruptControlTx(ctx, tx, id, "", reason, &affected); err != nil {
			return err
		}
	}
	return s.commitEvents(ctx, tx, affected...)
}

func interruptControlTx(ctx context.Context, tx *sql.Tx, id, expectedRun, reason string, affected *[]string) (*core.TaskControl, error) {
	var err error
	var parent string
	var status core.TaskStatus
	if err = tx.QueryRowContext(ctx, `SELECT parent_id,status FROM tasks WHERE id=?`, id).Scan(&parent, &status); err != nil {
		return nil, err
	}
	c, err := controlAt(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if Terminal(status) || c.UserInterrupted {
		return c, nil
	}
	var actual string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE task_id=? ORDER BY started_at DESC LIMIT 1`, id).Scan(&actual); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if expectedRun != "" && expectedRun != actual {
		return nil, ErrControlConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_controls(task_id,user_interrupted,reason) VALUES(?,1,?) ON CONFLICT(task_id) DO UPDATE SET user_interrupted=1,reason=excluded.reason,revision=revision+1`, id, reason)
	if err != nil {
		return nil, err
	}
	*affected = append(*affected, id)
	if parent != "" {
		*affected = append(*affected, parent)
		_, err = tx.ExecContext(ctx, `INSERT INTO task_controls(task_id,dispatch_paused,reason) VALUES(?,1,'A child was interrupted by the user; no automatic redispatch') ON CONFLICT(task_id) DO UPDATE SET dispatch_paused=1,reason=excluded.reason,revision=revision+1`, parent)
		if err != nil {
			return nil, err
		}
		if err = controlEvent(ctx, tx, parent, "dispatch_paused", map[string]string{"task_id": id, "reason": "user_interrupted"}); err != nil {
			return nil, err
		}
	}
	c, err = controlAt(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err = controlEvent(ctx, tx, id, "task_interrupt_requested", c); err != nil {
		return nil, err
	}
	return c, nil
}
func (s *Store) BlockTask(ctx context.Context, id, dependency string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_controls(task_id,blocked_by,reason) VALUES(?,?,'Upstream was interrupted by the user; not executed') ON CONFLICT(task_id) DO UPDATE SET blocked_by=excluded.blocked_by,reason=excluded.reason,revision=revision+1`, id, dependency)
	return err
}

// RetryTask creates a new root request and its durable link atomically. It never
// revives a terminal run or unlocks the old Leader's automatic dispatch fence.
func (s *Store) RetryTask(ctx context.Context, source string, revision int, next *core.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := controlAt(ctx, tx, source)
	if err != nil {
		return err
	}
	if c.Revision != revision || c.ReplacementID != "" {
		return ErrControlConflict
	}
	if err = checkExecutionRetry(ctx, tx, source); err != nil {
		return err
	}
	if err = checkTaskTarget(ctx, tx, next); err != nil {
		return err
	}
	if err = insertPendingTask(ctx, tx, next, false); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_controls(task_id,retry_of) VALUES(?,?)`, next.ID, source); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_controls(task_id,replacement_task_id) VALUES(?,?) ON CONFLICT(task_id) DO UPDATE SET replacement_task_id=excluded.replacement_task_id,revision=revision+1`, source, next.ID); err != nil {
		return err
	}
	if err = controlEvent(ctx, tx, source, "task_retry_requested", map[string]string{"replacement_task_id": next.ID}); err != nil {
		return err
	}
	if err = controlEvent(ctx, tx, next.ID, "task_created", next.Title); err != nil {
		return err
	}
	return s.commitEvents(ctx, tx, source, next.ID)
}

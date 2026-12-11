package store

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrNotificationConflict = errors.New("notification server or cursor changed; refresh before retrying")
	ErrNotificationGone     = errors.New("notification is no longer retained")
)

// NotificationResult adds the legacy single-chat fallback without changing the
// original task-notifications wire format.
type NotificationResult struct {
	TaskNotification
	EmployeeID string `json:"employee_id"`
}

type NotificationResults struct {
	ServerID     string               `json:"server_id"`
	Cursor       string               `json:"cursor"`
	RetainedFrom string               `json:"retained_from"`
	More         bool                 `json:"more"`
	Reset        bool                 `json:"reset"`
	Gap          bool                 `json:"gap"`
	Items        []NotificationResult `json:"items"`
	ReadIDs      []string             `json:"read_ids"`
	IgnoredIDs   []string             `json:"ignored_ids"`
}

func (s *Store) NotificationServerID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT server_id FROM notification_instance WHERE id=1`).Scan(&id)
	return id, err
}

// NotificationInbox reads result entries, retention boundaries and their shared
// receipts in one SQLite snapshot. active is the full, successful L1 snapshot;
// callers serialize its acquisition with L1 receipt writes before entering Store.
func (s *Store) NotificationInbox(ctx context.Context, cursor string, active map[string]bool) (*NotificationResults, map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	results := &NotificationResults{ReadIDs: []string{}, IgnoredIDs: []string{}}
	if err = tx.QueryRowContext(ctx, `SELECT server_id FROM notification_instance WHERE id=1`).Scan(&results.ServerID); err != nil {
		return nil, nil, err
	}
	b, err := journalBounds(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	page, items, err := resultPage(ctx, tx, b, cursor)
	if err != nil {
		return nil, nil, err
	}
	results.Cursor, results.More, results.Reset, results.Gap = page.Cursor, page.More, page.Reset, page.Gap
	results.Items, results.RetainedFrom = items, b.cursor(b.low)
	if err := loadResultReceipts(ctx, tx, b, results); err != nil {
		return nil, nil, err
	}
	read, err := reconcileActionReads(ctx, tx, active)
	if err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, err
	}
	return results, read, nil
}

func loadResultReceipts(ctx context.Context, tx *sql.Tx, b notificationBounds, results *NotificationResults) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,receipt FROM task_notifications WHERE receipt!='unread' ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var receipt string
		if err := rows.Scan(&seq, &receipt); err != nil {
			return err
		}
		if receipt == "read" {
			results.ReadIDs = append(results.ReadIDs, b.cursor(seq))
		} else if receipt == "ignored" {
			results.IgnoredIDs = append(results.IgnoredIDs, b.cursor(seq))
		}
	}
	return rows.Err()
}

func reconcileActionReads(ctx context.Context, tx *sql.Tx, active map[string]bool) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM notification_action_reads`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	read := make(map[string]bool)
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if active[id] {
			read[id] = true
		} else {
			stale = append(stale, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, id := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_action_reads WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	return read, nil
}

// NotificationReceipt contains a validated operation. ActionIDs contains only
// submitted action IDs intersected with the live snapshot, never newly seen IDs.
type NotificationReceipt struct {
	ServerID      string
	ResultID      string
	ThroughCursor string
	State         string
	ActionIDs     []string
}

func (s *Store) ApplyNotificationReceipt(ctx context.Context, receipt NotificationReceipt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var serverID string
	if err := tx.QueryRowContext(ctx, `SELECT server_id FROM notification_instance WHERE id=1`).Scan(&serverID); err != nil {
		return err
	}
	if serverID != receipt.ServerID {
		return ErrNotificationConflict
	}
	if receipt.ResultID != "" || receipt.ThroughCursor != "" {
		if err := applyResultReceipt(ctx, tx, receipt); err != nil {
			return err
		}
	}
	for _, id := range receipt.ActionIDs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_action_reads(id) VALUES(?)`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func applyResultReceipt(ctx context.Context, tx *sql.Tx, r NotificationReceipt) error {
	cursor := r.ResultID
	if r.ThroughCursor != "" {
		cursor = r.ThroughCursor
	}
	epoch, seq, err := ParseTaskNotificationCursor(cursor)
	if err != nil {
		return err
	}
	b, err := journalBounds(ctx, tx)
	if err != nil {
		return err
	}
	if epoch != b.epoch || seq > b.high {
		return ErrNotificationConflict
	}
	if r.ThroughCursor != "" {
		_, err = tx.ExecContext(ctx, `UPDATE task_notifications SET receipt='read' WHERE id<=? AND receipt='unread'`, seq)
		return err
	}
	var prior string
	err = tx.QueryRowContext(ctx, `SELECT receipt FROM task_notifications WHERE id=?`, seq).Scan(&prior)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotificationGone
	}
	if err != nil {
		return err
	}
	// State can only advance: unread -> read -> ignored (or skip read).
	if prior == "ignored" || prior == r.State {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE task_notifications SET receipt=? WHERE id=?`, r.State, seq)
	return err
}

// NotificationTarget is deliberately limited to routing references. Nothing
// in the inbox requires decoding plans, task bodies, commands or prompt text.
type NotificationTarget struct {
	TaskID         string `json:"task_id"`
	ProjectID      string `json:"project_id"`
	ConversationID string `json:"conversation_id"`
	EmployeeID     string `json:"employee_id"`
	LoopID         string `json:"loop_id"`
}

// NotificationTargets resolves the durable references for live requests and
// reads standalone blocked iterations. It never calls back into live services.
func (s *Store) NotificationTargets(ctx context.Context, taskIDs map[string]bool) (map[string]NotificationTarget, []NotificationTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	targets := make(map[string]NotificationTarget, len(taskIDs))
	// A request may be on a member run. Follow its parent tasks up to the
	// current Loop iteration (UNION also guards against bad cyclic data).
	stmt, err := tx.PrepareContext(ctx, `WITH RECURSIVE lineage(id,parent_id) AS (
			SELECT id,parent_id FROM tasks WHERE id=?1
			UNION SELECT t.id,t.parent_id FROM tasks t JOIN lineage l ON t.id=l.parent_id
		)
		SELECT t.id,t.project_id,t.conversation_id,t.assigned_employee_id,coalesce((
			SELECT j.id FROM lineage l JOIN loop_job_runs r ON r.task_id=l.id
			JOIN loop_jobs j ON j.id=r.loop_id
			WHERE j.current_task_id=l.id OR j.attention_task_id=l.id LIMIT 1
		),'') FROM tasks t WHERE t.id=?1`)
	if err != nil {
		return nil, nil, err
	}
	defer stmt.Close()
	for id := range taskIDs {
		var t NotificationTarget
		err := stmt.QueryRowContext(ctx, id).Scan(&t.TaskID, &t.ProjectID, &t.ConversationID, &t.EmployeeID, &t.LoopID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		targets[id] = t
	}
	rows, err := tx.QueryContext(ctx, `SELECT j.attention_task_id,j.project_id,j.conversation_id,t.assigned_employee_id,j.id
		FROM loop_jobs j JOIN tasks t ON t.id=j.attention_task_id WHERE j.status='paused' AND j.attention_task_id!=''`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var waiting []NotificationTarget
	for rows.Next() {
		var t NotificationTarget
		if err := rows.Scan(&t.TaskID, &t.ProjectID, &t.ConversationID, &t.EmployeeID, &t.LoopID); err != nil {
			return nil, nil, err
		}
		waiting = append(waiting, t)
	}
	return targets, waiting, rows.Err()
}

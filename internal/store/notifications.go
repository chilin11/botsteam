package store

import (
	"context"
	"database/sql"
	"encoding/json"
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
	// The transaction serializes receipt changes on the single SQLite connection.
	// Do not hold the global writer lock while scanning the retained journal.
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
	if len(stale) > 0 {
		data, err := json.Marshal(stale)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_action_reads WHERE id IN (SELECT value FROM json_each(?))`, string(data)); err != nil {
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
	ResultIDs     []string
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
	// A viewed conversation acknowledges only the exact IDs in the rendered
	// snapshot, never the global cursor or a later result in the same chat.
	if len(receipt.ResultIDs) > 0 {
		b, err := journalBounds(ctx, tx)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(receipt.ResultIDs))
		for _, id := range receipt.ResultIDs {
			epoch, seq, err := ParseTaskNotificationCursor(id)
			if err != nil || epoch != b.epoch || seq > b.high {
				return ErrNotificationConflict
			}
			if seq < b.low {
				return ErrNotificationGone
			}
			ids = append(ids, seq)
		}
		data, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE task_notifications SET receipt='read' WHERE receipt='unread' AND id IN (SELECT value FROM json_each(?))`, string(data)); err != nil {
			return err
		}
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
	refs, err := s.notificationReferences(ctx, taskIDs, false)
	return refs.Targets, refs.Waiting, err
}

type NotificationReferences struct {
	Targets map[string]NotificationTarget
	Waiting []NotificationTarget
	Drafts  map[string]string
}

// PendingNotificationReferences resolves live requests, plans and paused loops in one snapshot.
func (s *Store) PendingNotificationReferences(ctx context.Context, taskIDs map[string]bool) (NotificationReferences, error) {
	return s.notificationReferences(ctx, taskIDs, true)
}

func (s *Store) notificationReferences(ctx context.Context, taskIDs map[string]bool, plans bool) (NotificationReferences, error) {
	refs := NotificationReferences{Targets: make(map[string]NotificationTarget, len(taskIDs)), Drafts: map[string]string{}}
	data, err := json.Marshal(taskIDs)
	if err != nil {
		return refs, err
	}
	// Keep the source ID in the recursive key: siblings share ancestors, and
	// UNION terminates even if a corrupt parent chain contains a cycle.
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE drafts AS (
 SELECT draft_id,root_task_id FROM task_plan_drafts WHERE ?2 AND state='awaiting_confirmation'
 ), requested(id) AS (SELECT key FROM json_each(?1) UNION SELECT root_task_id FROM drafts),
 lineage(source,id,parent_id) AS (
 SELECT t.id,t.id,t.parent_id FROM requested a CROSS JOIN tasks t ON t.id=a.id
 UNION SELECT l.source,t.id,t.parent_id FROM lineage l JOIN tasks t ON t.id=l.parent_id
 ), loops AS (
 SELECT l.source,j.id FROM lineage l CROSS JOIN loop_job_runs r ON r.task_id=l.id
 JOIN loop_jobs j ON j.id=r.loop_id WHERE j.current_task_id=l.id OR j.attention_task_id=l.id
 )
 SELECT 0,t.id,t.project_id,t.conversation_id,t.assigned_employee_id,coalesce(l.id,''),coalesce(d.draft_id,'')
 FROM requested a CROSS JOIN tasks t ON t.id=a.id LEFT JOIN loops l ON l.source=t.id LEFT JOIN drafts d ON d.root_task_id=t.id
 UNION ALL SELECT 1,j.attention_task_id,j.project_id,j.conversation_id,t.assigned_employee_id,j.id,''
 FROM loop_jobs j JOIN tasks t ON t.id=j.attention_task_id WHERE j.status='paused' AND j.attention_task_id!=''`, string(data), plans)
	if err != nil {
		return refs, err
	}
	defer rows.Close()
	for rows.Next() {
		var t NotificationTarget
		var waiting bool
		var draft string
		if err := rows.Scan(&waiting, &t.TaskID, &t.ProjectID, &t.ConversationID, &t.EmployeeID, &t.LoopID, &draft); err != nil {
			return refs, err
		}
		if waiting {
			refs.Waiting = append(refs.Waiting, t)
		} else {
			refs.Targets[t.TaskID] = t
		}
		if draft != "" {
			refs.Drafts[draft] = t.TaskID
		}
	}
	return refs, rows.Err()
}

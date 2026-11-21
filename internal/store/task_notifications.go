package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

const TaskNotificationRetention = 1000
const taskNotificationPageSize = 50

var ErrTaskNotificationCursor = errors.New("invalid task notification cursor")

type TaskNotification struct {
	ID             string `json:"id"`
	TaskID         string `json:"task_id"`
	ProjectID      string `json:"project_id"`
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	CreatedAt      string `json:"created_at"`
}

type TaskNotificationPage struct {
	Items  []TaskNotification `json:"items"`
	Cursor string             `json:"cursor"`
	More   bool               `json:"more"`
	Reset  bool               `json:"reset"`
	Gap    bool               `json:"gap"`
}

// InitTaskNotifications installs a durable, bounded journal. Triggers cover all
// terminal writers, including crash recovery and status-only updates. No legacy
// tasks are backfilled. Call at server startup before accepting requests.
func (s *Store) InitTaskNotifications(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS task_notification_meta (
			id INTEGER PRIMARY KEY CHECK(id=1), epoch TEXT NOT NULL);
		INSERT OR IGNORE INTO task_notification_meta VALUES(1,lower(hex(randomblob(16))));
		CREATE TABLE IF NOT EXISTS task_notifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL,
			project_id TEXT NOT NULL, conversation_id TEXT NOT NULL,
			status TEXT NOT NULL, created_at TEXT NOT NULL);
		CREATE TRIGGER IF NOT EXISTS task_notification_terminal AFTER UPDATE OF status ON tasks
		WHEN NEW.parent_id='' AND OLD.status IN ('pending','running')
			AND NEW.status IN ('completed','failed','interrupted')
		BEGIN
			INSERT INTO task_notifications(task_id,project_id,conversation_id,status,created_at)
			VALUES(NEW.id,NEW.project_id,NEW.conversation_id,NEW.status,strftime('%Y-%m-%dT%H:%M:%fZ','now'));
			DELETE FROM task_notifications WHERE id <= last_insert_rowid()-1000;
		END;
	`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// TaskNotifications is global: never filter by the currently selected project.
// Epoch protects clients after switching/restoring databases. Missing/foreign or
// future cursors establish a baseline, while expired cursors return retained
// entries with Gap=true. ID order is commit order, not a mutable task timestamp.
func (s *Store) TaskNotifications(ctx context.Context, cursor string) (*TaskNotificationPage, error) {
	var epoch string
	var after int64
	if cursor != "" {
		parts := strings.Split(cursor, ":")
		if len(parts) != 2 || len(parts[0]) != 32 || len(parts[1]) > 19 {
			return nil, ErrTaskNotificationCursor
		}
		for _, c := range parts[0] {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return nil, ErrTaskNotificationCursor
			}
		}
		var err error
		after, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || after < 0 || strconv.FormatInt(after, 10) != parts[1] {
			return nil, ErrTaskNotificationCursor
		}
		epoch = parts[0]
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var current string
	var high, low int64
	if err = tx.QueryRowContext(ctx, `SELECT epoch FROM task_notification_meta WHERE id=1`).Scan(&current); err != nil {
		return nil, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(max(id),0),coalesce(min(id),0) FROM task_notifications`).Scan(&high, &low); err != nil {
		return nil, err
	}
	format := func(id int64) string { return current + ":" + strconv.FormatInt(id, 10) }
	page := &TaskNotificationPage{Items: []TaskNotification{}, Cursor: format(high)}
	if cursor == "" || epoch != current || after > high {
		page.Reset = true
		return page, nil
	}
	page.Gap = low > 0 && after < low-1
	rows, err := tx.QueryContext(ctx, `SELECT id,task_id,project_id,conversation_id,status,created_at
		FROM task_notifications WHERE id>? ORDER BY id LIMIT ?`, after, taskNotificationPageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == taskNotificationPageSize {
			page.More = true
			break
		}
		var item TaskNotification
		var id int64
		if err = rows.Scan(&id, &item.TaskID, &item.ProjectID, &item.ConversationID, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.ID = format(id)
		page.Items = append(page.Items, item)
		page.Cursor = item.ID
	}
	return page, rows.Err()
}

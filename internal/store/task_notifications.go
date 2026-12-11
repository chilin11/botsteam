package store

import (
	"context"
	"database/sql"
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
		CREATE TABLE IF NOT EXISTS notification_instance (
			id INTEGER PRIMARY KEY CHECK(id=1), server_id TEXT NOT NULL);
		INSERT OR IGNORE INTO notification_instance VALUES(1,lower(hex(randomblob(16))));
		CREATE TABLE IF NOT EXISTS notification_action_reads (id TEXT PRIMARY KEY);
	`)
	if err != nil {
		return err
	}
	var columns int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('task_notifications') WHERE name='receipt'`).Scan(&columns); err != nil {
		return err
	}
	if columns == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE task_notifications ADD COLUMN receipt TEXT NOT NULL DEFAULT 'unread' CHECK(receipt IN ('unread','read','ignored'))`); err != nil {
			return err
		}
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('task_notifications') WHERE name='employee_id'`).Scan(&columns); err != nil {
		return err
	}
	if columns == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE task_notifications ADD COLUMN employee_id TEXT NOT NULL DEFAULT '';
			UPDATE task_notifications SET employee_id=coalesce((SELECT assigned_employee_id FROM tasks WHERE tasks.id=task_notifications.task_id),'')`); err != nil {
			return err
		}
	}
	// Replace the old trigger atomically with its reference-only v1 payload.
	_, err = tx.ExecContext(ctx, `
		DROP TRIGGER IF EXISTS task_notification_terminal;
		CREATE TRIGGER task_notification_terminal AFTER UPDATE OF status ON tasks
		WHEN NEW.parent_id='' AND OLD.status IN ('pending','running')
			AND NEW.status IN ('completed','failed','interrupted')
		BEGIN
			INSERT INTO task_notifications(task_id,project_id,conversation_id,employee_id,status,created_at)
			VALUES(NEW.id,NEW.project_id,NEW.conversation_id,NEW.assigned_employee_id,NEW.status,strftime('%Y-%m-%dT%H:%M:%fZ','now'));
			DELETE FROM task_notifications WHERE id <= (SELECT id FROM task_notifications ORDER BY id DESC LIMIT 1 OFFSET 1000);
		END;
	`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ParseTaskNotificationCursor validates the canonical, lossless wire format.
// The empty optional cursor is handled by the caller, not by this parser.
func ParseTaskNotificationCursor(cursor string) (string, int64, error) {
	epoch, seq, ok := strings.Cut(cursor, ":")
	if !ok || len(epoch) != 32 || len(seq) > 19 {
		return "", 0, ErrTaskNotificationCursor
	}
	for _, c := range epoch {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", 0, ErrTaskNotificationCursor
		}
	}
	after, err := strconv.ParseInt(seq, 10, 64)
	if err != nil || after < 0 || strconv.FormatInt(after, 10) != seq {
		return "", 0, ErrTaskNotificationCursor
	}
	return epoch, after, nil
}

type notificationBounds struct {
	epoch     string
	high, low int64
}

func (b notificationBounds) cursor(id int64) string {
	return b.epoch + ":" + strconv.FormatInt(id, 10)
}

func journalBounds(ctx context.Context, tx *sql.Tx) (b notificationBounds, err error) {
	err = tx.QueryRowContext(ctx, `SELECT epoch,
		coalesce((SELECT max(id) FROM task_notifications),0),
		coalesce((SELECT min(id) FROM task_notifications),0)
		FROM task_notification_meta WHERE id=1`).Scan(&b.epoch, &b.high, &b.low)
	return
}

// Shared paging for the legacy and versioned endpoints. The legacy JSON shape
// stays unchanged; both endpoints advance by journal entries, not unread entries.
func resultPage(ctx context.Context, tx *sql.Tx, b notificationBounds, cursor string) (TaskNotificationPage, []NotificationResult, error) {
	page := TaskNotificationPage{Items: []TaskNotification{}, Cursor: b.cursor(b.high)}
	items := []NotificationResult{}
	var epoch string
	var after int64
	if cursor != "" {
		var err error
		epoch, after, err = ParseTaskNotificationCursor(cursor)
		if err != nil {
			return page, nil, err
		}
	}
	if cursor == "" || epoch != b.epoch || after > b.high {
		page.Reset = true
		return page, items, nil
	}
	page.Gap = b.low > 0 && after < b.low-1
	rows, err := tx.QueryContext(ctx, `SELECT id,task_id,project_id,conversation_id,status,created_at,employee_id
		FROM task_notifications WHERE id>? ORDER BY id LIMIT ?`, after, taskNotificationPageSize+1)
	if err != nil {
		return page, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(items) == taskNotificationPageSize {
			page.More = true
			break
		}
		var item NotificationResult
		var id int64
		if err = rows.Scan(&id, &item.TaskID, &item.ProjectID, &item.ConversationID, &item.Status, &item.CreatedAt, &item.EmployeeID); err != nil {
			return page, nil, err
		}
		item.ID = b.cursor(id)
		items = append(items, item)
		page.Cursor = item.ID
	}
	return page, items, rows.Err()
}

// TaskNotifications is the original global task journal route's data source.
func (s *Store) TaskNotifications(ctx context.Context, cursor string) (*TaskNotificationPage, error) {
	if cursor != "" {
		if _, _, err := ParseTaskNotificationCursor(cursor); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	b, err := journalBounds(ctx, tx)
	if err != nil {
		return nil, err
	}
	page, items, err := resultPage(ctx, tx, b, cursor)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		page.Items = append(page.Items, item.TaskNotification)
	}
	return &page, nil
}

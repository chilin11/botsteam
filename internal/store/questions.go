package store

import (
	"context"
	"errors"

	"botsteam/internal/core"
)

// QuestionAnswers reads only durable user decisions, not a member's chat or
// potentially large unrelated tool history. Callers must enforce task ownership.
func (s *Store) QuestionAnswers(ctx context.Context, taskID string, afterID int64, limit int) ([]core.Event, error) {
	if taskID == "" || afterID < 0 || limit < 1 || limit > 33 {
		return nil, errors.New("bounded question decision query required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, run_id, type, payload, created_at FROM events WHERE task_id = ? AND type = 'question_answered' AND id > ? ORDER BY id ASC LIMIT ?`, taskID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Event{}
	for rows.Next() {
		var event core.Event
		if err := rows.Scan(&event.ID, &event.TaskID, &event.RunID, &event.Type, &event.Payload, &event.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// TaskFinalReply is the authoritative assistant text, never a handoff or stream preview.
// Old, interrupted and execution-failed tasks may have no saved final reply.
type TaskFinalReply struct {
	Text    string
	RunID   string
	EventID int64
}

func (s *Store) GetTaskFinalReply(ctx context.Context, taskID string) (*TaskFinalReply, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result TaskFinalReply
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT id,run_id,payload FROM events WHERE task_id=? AND type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY id DESC LIMIT 1`, taskID).Scan(&result.EventID, &result.RunID, &payload)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var data struct {
		Reply *string `json:"reply"`
	}
	if err := json.Unmarshal([]byte(payload), &data); err != nil {
		return nil, err
	}
	if data.Reply == nil {
		return nil, nil
	}
	result.Text = *data.Reply
	return &result, nil
}

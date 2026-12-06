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
	// "+id" keeps the planner on ix_events_task_type: sorting the few terminal
	// rows beats walking a long-running task's whole event stream backwards.
	err := s.db.QueryRowContext(ctx, `SELECT id,run_id,payload FROM events WHERE task_id=? AND type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY +id DESC LIMIT 1`, taskID).Scan(&result.EventID, &result.RunID, &payload)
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

// taskStreamedTextMax bounds how much of a Run's streamed text is read back.
const taskStreamedTextMax = 256 << 10

// TaskStreamedText is the assistant text a task's latest speaking Run streamed.
// It is never a final reply: a failed/cancelled Run may still have produced a
// complete answer before teardown failed, or only part of one.
type TaskStreamedText struct {
	Text      string
	RunID     string
	Truncated bool
}

func (s *Store) GetTaskStreamedText(ctx context.Context, taskID string) (*TaskStreamedText, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var runID string
	err := s.db.QueryRowContext(ctx, `SELECT run_id FROM events WHERE task_id=? AND type='text_delta' ORDER BY id DESC LIMIT 1`, taskID).Scan(&runID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM events WHERE task_id=? AND type='text_delta' AND run_id=? ORDER BY id`, taskID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &TaskStreamedText{RunID: runID}
	var b []byte
	for rows.Next() {
		var part string
		if err = rows.Scan(&part); err != nil {
			return nil, err
		}
		if len(b)+len(part) > taskStreamedTextMax {
			out.Truncated = true
			break
		}
		b = append(b, part...)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out.Text = string(b)
	if out.Text == "" {
		return nil, nil
	}
	return out, nil
}

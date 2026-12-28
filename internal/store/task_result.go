package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// TaskFinalReply is the authoritative assistant text, never a handoff or stream preview.
// Old, interrupted and execution-failed tasks may have no saved final reply.
type TaskFinalReply struct {
	Text       string
	RunID      string
	EventID    int64
	ReadSource *DeliveryVersion `json:"-"`
}

// terminalEvent is a task's latest terminal event; nil when none exists.
type terminalEvent struct {
	id          int64
	runID, kind string
	payload     []byte
}

// Callers hold s.mu. "+id" keeps the planner on ix_events_task_type: sorting
// the few terminal rows beats walking a long-running task's whole event stream.
func (s *Store) latestTerminalEvent(ctx context.Context, taskID string) (*terminalEvent, error) {
	var ev terminalEvent
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT id,run_id,type,payload FROM events WHERE task_id=? AND type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY +id DESC LIMIT 1`, taskID).Scan(&ev.id, &ev.runID, &ev.kind, &payload)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ev.payload = []byte(payload)
	return &ev, nil
}

func (s *Store) GetTaskFinalReply(ctx context.Context, taskID string) (*TaskFinalReply, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ev, err := s.latestTerminalEvent(ctx, taskID)
	if ev == nil || err != nil {
		return nil, err
	}
	var data struct {
		Reply *string `json:"reply"`
	}
	if err := json.Unmarshal(ev.payload, &data); err != nil {
		return nil, err
	}
	if data.Reply == nil {
		return nil, nil
	}
	return &TaskFinalReply{Text: *data.Reply, RunID: ev.runID, EventID: ev.id}, nil
}

// GetTaskUnconfirmedReply is deliberately separate from authoritative
// final replies. Callers must apply the same conversation visibility fence.
func (s *Store) GetTaskUnconfirmedReply(ctx context.Context, taskID string) (*TaskStreamedText, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ev, err := s.latestTerminalEvent(ctx, taskID)
	if ev == nil || err != nil || ev.kind != "task_interrupted" {
		return nil, err
	}
	var data struct {
		Outcome  string `json:"outcome"`
		Captured string `json:"captured_reply"`
	}
	if err := json.Unmarshal(ev.payload, &data); err != nil {
		return nil, err
	}
	if data.Outcome != "completion_unconfirmed" || data.Captured == "" {
		return nil, nil
	}
	return &TaskStreamedText{Text: data.Captured, RunID: ev.runID}, nil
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
	return s.streamedText(ctx, taskID, runID)
}

// A failed task can still have a settled reply. In that case task_result
// serves reply, not partial_output; don't load a superseded stream for its size.
func (s *Store) FailedTaskOutput(ctx context.Context, taskID string) (bool, *TaskStreamedText, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var reply bool
	var run sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT
		coalesce((SELECT CASE WHEN json_valid(payload) THEN json_type(payload,'$.reply')='text' AND json_extract(payload,'$.reply')<>'' END
		 FROM events WHERE task_id=?1 AND type='task_failed' ORDER BY id DESC LIMIT 1),0),
		(SELECT run_id FROM events WHERE task_id=?1 AND type='text_delta' ORDER BY id DESC LIMIT 1)`, taskID).Scan(&reply, &run)
	if err != nil || reply || !run.Valid {
		return reply, nil, err
	}
	partial, err := s.streamedText(ctx, taskID, run.String)
	return false, partial, err
}

func (s *Store) streamedText(ctx context.Context, taskID, runID string) (*TaskStreamedText, error) {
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

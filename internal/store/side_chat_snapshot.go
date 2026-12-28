package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func (s *Store) SideChatSnapshot(ctx context.Context, scope core.SideChatScope) (core.SideChatSnapshot, error) {
	s.mu.RLock()
	snap, err := s.readSideChat(ctx, scope)
	s.mu.RUnlock()
	if err != nil {
		return core.SideChatSnapshot{}, err
	}
	for i := range snap.Turns {
		t := &snap.Turns[i]
		t.Request = permissions.RedactAuditText(t.Request)
		t.FinalReply = permissions.RedactAuditText(t.FinalReply)
		t.Progress = permissions.RedactAuditText(t.Progress)
	}
	return snap, nil
}

func (s *Store) readSideChat(ctx context.Context, scope core.SideChatScope) (core.SideChatSnapshot, error) {
	var snap core.SideChatSnapshot
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()
	policy, err := memoryPolicyFor(ctx, tx, scope.ProjectID)
	if err != nil {
		return snap, err
	}
	snap.AsOf = time.Now().UTC()
	snap.Scope = scope
	snap.PolicyRevision = policy.Revision
	// Unlike native session markers, task/event rows cannot prove membership
	// in an off epoch. Never infer it from task timestamps or Run IDs.
	snap.HistoryDisabled = policy.CrossProject == MemoryOff

	where := `project_id=? AND parent_id='' AND kind='' AND channel=? AND `
	args := []any{scope.ProjectID, scope.Channel}
	var exists bool
	switch {
	case scope.Channel == core.ChannelProject && strings.TrimSpace(scope.ConversationID) != "" && scope.EmployeeID == "":
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE project_id=? AND id=? AND archived=0)`, scope.ProjectID, scope.ConversationID).Scan(&exists)
		where += `conversation_id=?`
		args = append(args, scope.ConversationID)
	case scope.Channel == core.ChannelDirect && strings.TrimSpace(scope.EmployeeID) != "" && scope.ConversationID == "":
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM employees WHERE id=? AND disabled=0)`, scope.EmployeeID).Scan(&exists)
		where += `conversation_id='' AND mode='direct' AND assigned_employee_id=?`
		args = append(args, scope.EmployeeID)
	default:
		return snap, ErrConversationNotFound
	}
	if err != nil {
		return snap, err
	}
	if !exists {
		return snap, ErrConversationNotFound
	}
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE status IN ('pending','running'))>0 FROM tasks WHERE `+where, args...).Scan(&snap.TotalTurns, &snap.Running)
	if err != nil {
		return snap, err
	}
	snap.OmittedTurns = snap.TotalTurns
	if snap.HistoryDisabled || snap.TotalTurns == 0 {
		return snap, nil
	}

	// A queue of newer requests must not evict the active Run. Pick IDs
	// first, then read only the selected bodies in chronological order.
	rows, err := tx.QueryContext(ctx, `SELECT id,created_at,status,CASE WHEN trim(description)='' THEN title ELSE description END,
		COALESCE((SELECT CASE WHEN e.type='task_'||t.status AND json_valid(e.payload) AND json_type(e.payload,'$.reply')='text'
			THEN json_extract(e.payload,'$.reply') END FROM events e WHERE e.task_id=t.id AND t.status IN ('completed','failed')
			AND e.type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY +e.id DESC LIMIT 1),'')
		FROM tasks t WHERE id IN (SELECT id FROM tasks WHERE `+where+`
		ORDER BY (status='running') DESC,(status='pending') DESC,created_at DESC,id DESC LIMIT 12)
		ORDER BY created_at,id`, args...)
	if err != nil {
		return snap, err
	}
	defer rows.Close()
	for rows.Next() {
		var t core.SideChatTurn
		if err = rows.Scan(&t.TaskID, &t.CreatedAt, &t.Status, &t.Request, &t.FinalReply); err != nil {
			return snap, err
		}
		t.Unconfirmed = t.Status == core.TaskRunning || t.Status == core.TaskPending
		snap.Turns = append(snap.Turns, t)
	}
	if err = rows.Err(); err != nil {
		return snap, err
	}
	snap.OmittedTurns -= len(snap.Turns)
	for i := range snap.Turns {
		t := &snap.Turns[i]
		if t.Status == core.TaskRunning {
			t.Progress, err = sideChatProgress(ctx, tx, t.TaskID)
			if err != nil {
				return snap, err
			}
		}
	}
	return snap, nil
}

func sideChatProgress(ctx context.Context, tx *sql.Tx, task string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM events WHERE task_id=? AND type='text_delta' AND run_id=(
		SELECT id FROM runs WHERE task_id=? AND status IN ('starting','running') AND finished_at IS NULL ORDER BY started_at DESC,id DESC LIMIT 1)
		ORDER BY id LIMIT 512`, task, task)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var body strings.Builder
	for rows.Next() {
		var part string
		if err = rows.Scan(&part); err != nil {
			return "", err
		}
		if body.Len()+len(part) > 64<<10 {
			break
		}
		body.WriteString(part)
	}
	return body.String(), rows.Err()
}

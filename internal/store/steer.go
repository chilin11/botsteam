package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"botsteam/internal/core"
)

// SteerMessage is a user instruction owned by exactly one root task.
type SteerMessage struct {
	ID, TaskID, Message, Status, RunID string
	Recipient                          bool // set by ClaimSteer for a fanout copy, not the root
}

// SteerRecipient identifies a distinct child queue entry and its assigned task.
type SteerRecipient struct {
	ID, TaskID, EmployeeID string
}

func (s *Store) GetSteer(ctx context.Context, id string) (*SteerMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var m SteerMessage
	err := s.db.QueryRowContext(ctx, `SELECT id,task_id,message,status,run_id FROM steer_messages WHERE id=?`, id).Scan(&m.ID, &m.TaskID, &m.Message, &m.Status, &m.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &m, err
}

// Use the task's own delivered copy, not the root's fanout event. A correction
// takes its place at submission, not when the runtime later acknowledged it.
// Automatic replies are not user input and must not use up the limit.
func (s *Store) TaskRecoveryInputs(ctx context.Context, taskID, autoReply string) ([]core.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT kind, run_id, content FROM (
		SELECT 'steer_delivered' AS kind, run_id, message AS content, created_at, id FROM steer_messages WHERE task_id=?1 AND status='delivered'
		UNION ALL SELECT type, run_id, payload, created_at, id FROM events WHERE task_id=?1 AND type='question_answered'
			AND coalesce(CASE WHEN json_valid(payload) THEN json_extract(payload,'$.answer.text') END,'')<>?2
		ORDER BY created_at,id LIMIT 65)`, taskID, autoReply)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var inputs []core.Event
	for rows.Next() {
		var ev core.Event
		if err := rows.Scan(&ev.Type, &ev.RunID, &ev.Payload); err != nil {
			return nil, err
		}
		if len(inputs) == 64 {
			return nil, errors.New("too many task corrections to restore safely")
		}
		inputs = append(inputs, ev)
	}
	return inputs, rows.Err()
}

// RunBelongsToTask reports whether runID is a recorded Run of taskID.
func (s *Store) RunBelongsToTask(ctx context.Context, runID, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE id=? AND task_id=?`, runID, taskID).Scan(&n)
	return n > 0, err
}

func steerEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, kind, id, message string) (*core.Event, error) {
	payload := map[string]string{"id": id}
	if kind == "steer_queued" {
		payload["message"] = message
	}
	return insertSteerEventTx(ctx, tx, taskID, runID, kind, payload)
}

func insertSteerEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, kind string, payload map[string]string) (*core.Event, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, taskID, runID, kind, string(raw), now)
	if err != nil {
		return nil, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &core.Event{ID: seq, TaskID: taskID, RunID: runID, Type: kind, Payload: string(raw), CreatedAt: now}, nil
}

// steerStatusEventTx routes child status updates to the owning root task.
func steerStatusEventTx(ctx context.Context, tx *sql.Tx, taskID, runID, id, status string) (*core.Event, error) {
	var rootID, rootTaskID, recipientTaskID, employeeID string
	err := tx.QueryRowContext(ctx, `SELECT r.root_steer_id, root.task_id, r.task_id, r.employee_id
		FROM steer_recipients r JOIN steer_messages root ON root.id=r.root_steer_id
		WHERE r.child_steer_id=? AND r.task_id=?`, id, taskID).Scan(&rootID, &rootTaskID, &recipientTaskID, &employeeID)
	if errors.Is(err, sql.ErrNoRows) {
		return steerEventTx(ctx, tx, taskID, runID, "steer_"+status, id, "")
	}
	if err != nil {
		return nil, err
	}
	return insertSteerEventTx(ctx, tx, rootTaskID, runID, "steer_recipient_"+status, map[string]string{
		"id": rootID, "recipient_task_id": recipientTaskID, "employee_id": employeeID, "recipient_steer_id": id,
	})
}

// QueueSteerFanout queues the root instruction and all recipient copies atomically.
func (s *Store) QueueSteerFanout(ctx context.Context, rootSteerID, rootTaskID, rootRunID, message string, recipients []SteerRecipient) ([]core.Event, error) {
	return s.queueFanout(ctx, rootSteerID, rootTaskID, rootRunID, message, recipients, "")
}
func (s *Store) QueueTargetedSteer(ctx context.Context, id, root, run, message string, target SteerRecipient, targetRun string) ([]core.Event, error) {
	if targetRun == "" {
		return nil, errors.New("target run required")
	}
	return s.queueFanout(ctx, id, root, run, message, []SteerRecipient{target}, targetRun)
}
func (s *Store) queueFanout(ctx context.Context, rootSteerID, rootTaskID, rootRunID, message string, recipients []SteerRecipient, targetRun string) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status, parent string
	if err = tx.QueryRowContext(ctx, `SELECT status,parent_id FROM tasks WHERE id=?`, rootTaskID).Scan(&status, &parent); err != nil {
		return nil, err
	}
	if parent != "" || (status != "pending" && status != "running") {
		return nil, errors.New("the root task is no longer running")
	}
	if rootSteerID == "" {
		return nil, errors.New("empty steer ID")
	}
	checkCapacity := func(taskID string) error {
		var count int
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`, taskID).Scan(&count); e != nil {
			return e
		}
		if count >= 20 {
			return errors.New("too many pending steering messages")
		}
		return nil
	}
	if err = checkCapacity(rootTaskID); err != nil {
		return nil, err
	}
	ids, tasks := map[string]bool{rootSteerID: true}, map[string]bool{}
	for _, r := range recipients {
		if r.ID == "" || r.TaskID == "" || r.EmployeeID == "" || ids[r.ID] || tasks[r.TaskID] {
			return nil, errors.New("invalid or duplicate steer recipient")
		}
		ids[r.ID], tasks[r.TaskID] = true, true
		var count int
		err = tx.QueryRowContext(ctx, `WITH RECURSIVE descendants(id) AS (
			SELECT id FROM tasks WHERE parent_id=? AND id<>?
			UNION SELECT t.id FROM tasks t JOIN descendants d ON t.parent_id=d.id WHERE t.id<>?
		) SELECT count(*) FROM tasks WHERE id=? AND id IN (SELECT id FROM descendants)
			AND assigned_employee_id=? AND status IN ('pending','running')`, rootTaskID, rootTaskID, rootTaskID, r.TaskID, r.EmployeeID).Scan(&count)
		if err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, errors.New("steer recipient is not an active descendant assigned to employee")
		}
		if err = checkCapacity(r.TaskID); err != nil {
			return nil, err
		}
	}
	rootMessage := message
	if targetRun != "" {
		target := recipients[0]
		var live bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t JOIN tasks p ON p.id=t.parent_id AND p.project_id=t.project_id AND p.conversation_id=t.conversation_id JOIN runs r ON r.task_id=t.id AND r.employee_id=t.assigned_employee_id LEFT JOIN task_controls c ON c.task_id=t.id WHERE p.id=? AND t.id=? AND t.status='running' AND r.id=? AND r.status IN ('starting','running') AND r.finished_at IS NULL AND coalesce(c.user_interrupted,0)=0)`, rootTaskID, target.TaskID, targetRun).Scan(&live)
		if err != nil {
			return nil, err
		}
		if !live {
			return nil, errors.New("target is not a running member of this turn")
		}
		rootMessage = "[Targeted user instruction for task " + target.TaskID + " only; coordinator copy, do not broadcast]\n" + message
	}
	now := time.Now().UTC()
	insert := func(id, taskID, message string) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES(?,?,?,'queued',?,?)`, id, taskID, message, now, now)
		return e
	}
	if err = insert(rootSteerID, rootTaskID, rootMessage); err != nil {
		return nil, err
	}
	payload := map[string]string{"id": rootSteerID, "message": message}
	if targetRun != "" {
		payload["target_task_id"] = recipients[0].TaskID
		payload["target_run_id"] = targetRun
	}
	ev, err := insertSteerEventTx(ctx, tx, rootTaskID, rootRunID, "steer_queued", payload)
	if err != nil {
		return nil, err
	}
	events := []core.Event{*ev}
	for _, r := range recipients {
		if err = insert(r.ID, r.TaskID, message); err != nil {
			return nil, err
		}
		if targetRun != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE steer_messages SET run_id=? WHERE id=?`, targetRun, r.ID); err != nil {
				return nil, err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO steer_recipients(root_steer_id,child_steer_id,task_id,employee_id) VALUES(?,?,?,?)`, rootSteerID, r.ID, r.TaskID, r.EmployeeID); err != nil {
			return nil, err
		}
		// This is only a snapshot for the queued event; ClaimSteer binds the
		// actual sending run later, and a queued message is not yet claimed.
		var childRunID string
		err = tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE task_id=? AND status IN ('starting','running') ORDER BY started_at DESC,id DESC LIMIT 1`, r.TaskID).Scan(&childRunID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ev, err = steerStatusEventTx(ctx, tx, r.TaskID, childRunID, r.ID, "queued")
		if err != nil {
			return nil, err
		}
		events = append(events, *ev)
	}
	if err = s.commitEvents(ctx, tx, rootTaskID); err != nil {
		return nil, err
	}
	return events, nil
}

// QueueSteer atomically stores the instruction and its replayable chat event.
func (s *Store) QueueSteer(ctx context.Context, id, taskID, runID, message string) (*core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status, parent string
	if err = tx.QueryRowContext(ctx, `SELECT status,parent_id FROM tasks WHERE id=?`, taskID).Scan(&status, &parent); err != nil {
		return nil, err
	}
	if parent != "" || (status != "pending" && status != "running") {
		return nil, errors.New("the root task is no longer running")
	}
	var outstanding int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`, taskID).Scan(&outstanding); err != nil {
		return nil, err
	}
	if outstanding >= 20 {
		return nil, errors.New("too many pending steering messages")
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES(?,?,?,'queued',?,?)`, id, taskID, message, now, now); err != nil {
		return nil, err
	}
	ev, err := steerEventTx(ctx, tx, taskID, runID, "steer_queued", id, message)
	if err != nil {
		return nil, err
	}
	if err = s.commitEvents(ctx, tx, ev.TaskID); err != nil {
		return nil, err
	}
	return ev, nil
}

const queuedSteer = `task_id=? AND status='queued' AND (run_id='' OR run_id=?)`

func (s *Store) HasQueuedSteer(ctx context.Context, taskID, runID string) (bool, error) {
	var queued bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM steer_messages WHERE `+queuedSteer+`)`, taskID, runID).Scan(&queued)
	return queued, err
}

// ClaimSteer marks one queued message as sent before the RPC. A lost response is
// uncertain and must never be blindly retried within this process.
func (s *Store) ClaimSteer(ctx context.Context, taskID, runID string) (*SteerMessage, error) {
	const eligible = queuedSteer
	if queued, err := s.HasQueuedSteer(ctx, taskID, runID); err != nil || !queued {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m := &SteerMessage{TaskID: taskID, RunID: runID}
	err = tx.QueryRowContext(ctx, `SELECT id,message,EXISTS(SELECT 1 FROM steer_recipients WHERE child_steer_id=m.id)
		FROM steer_messages m WHERE `+eligible+` ORDER BY created_at,id LIMIT 1`, taskID, runID).Scan(&m.ID, &m.Message, &m.Recipient)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE steer_messages SET status='sent',run_id=?,updated_at=? WHERE id=? AND `+eligible, runID, time.Now().UTC(), m.ID, taskID, runID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.Join(errors.New("steer claim conflict"), err)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	m.Status = "sent"
	return m, nil
}

// SteerReceiptNote keeps the transport state separate from the model's claim.
type SteerReceiptNote struct {
	TaskID    string `json:"task_id"`
	Transport string `json:"transport"`
	Report    string `json:"member_report,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func CollectSteerReports(reply TaskFinalReply, eligible map[string]string, notes map[string]SteerReceiptNote) {
	seen := map[string]bool{}
	var fence string
	for rest := reply.Text; rest != ""; {
		line, tail, _ := strings.Cut(rest, "\n")
		rest, line = tail, strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		line, ok := strings.CutPrefix(line, "[")
		if !ok {
			continue
		}
		id, body, ok := strings.Cut(line, " ")
		if !ok || eligible[id] == "" || eligible[id] != reply.RunID {
			continue
		}
		note := notes[id]
		note.Report, note.Reason = "", ""
		kind, detail, ok := strings.Cut(body, "]")
		detail = strings.TrimSpace(detail)
		if !seen[id] && ok && detail != "" {
			switch kind {
			case "applied", "pending", "unaffected", "superseded":
				note.Report, note.Reason = strings.Clone(kind), strings.Clone(BoundText(detail, 180))
			}
		}
		seen[id], notes[id] = true, note // any repeated claim stays ambiguous
	}
}

// Attach only copy IDs and self-reported states to the existing terminal
// event. No new event, notification, reply text or per-client lookup. A
// missing projection must never turn a successful task into a failure.
func steerReportStates(ctx context.Context, tx *sql.Tx, taskID, runID, reply string) map[string]string {
	if runID == "" || !strings.Contains(reply, "[steer_") {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.id FROM steer_messages m JOIN steer_recipients r ON r.child_steer_id=m.id AND r.task_id=m.task_id WHERE m.task_id=? AND m.run_id=? AND m.status='delivered'`, taskID, runID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	eligible := map[string]string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			return nil
		}
		eligible[id] = runID
	}
	if rows.Err() != nil || len(eligible) == 0 {
		return nil
	}
	notes := map[string]SteerReceiptNote{}
	CollectSteerReports(TaskFinalReply{Text: reply, RunID: runID}, eligible, notes)
	states := map[string]string{}
	for id, n := range notes {
		if n.Report != "" {
			states[id] = n.Report
		}
	}
	return states
}

// SteerCopy is a transport receipt, never proof that a requirement was implemented.
type SteerCopy struct {
	RootID, CopyID, TaskID, RunID, Status string
}

// ClaimedSteerCopies scopes the join to the current coordinator's claimed batch.
// Never reconstruct delivery from a model's reply or from the recipient list alone.
func (s *Store) ClaimedSteerCopies(ctx context.Context, taskID, runID string) ([]SteerCopy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT root.id,child.id,r.task_id,child.run_id,child.status
		FROM steer_messages root JOIN steer_recipients r ON r.root_steer_id=root.id
		JOIN steer_messages child ON child.id=r.child_steer_id AND child.task_id=r.task_id
		WHERE root.task_id=? AND root.run_id=? AND root.status='sent'
		ORDER BY root.created_at,root.id,r.task_id`, taskID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SteerCopy
	for rows.Next() {
		var c SteerCopy
		if err := rows.Scan(&c.RootID, &c.CopyID, &c.TaskID, &c.RunID, &c.Status); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeliverSteer accepts only a matching user-message boundary from the same Pi Run.
func (s *Store) DeliverSteer(ctx context.Context, taskID, runID, id, message string) (*core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE steer_messages SET status='delivered',updated_at=? WHERE id=? AND task_id=? AND run_id=? AND message=? AND status='sent'`, time.Now().UTC(), id, taskID, runID, message)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	ev, err := steerStatusEventTx(ctx, tx, taskID, runID, id, "delivered")
	if err != nil {
		return nil, err
	}
	if err = s.commitEvents(ctx, tx, ev.TaskID); err != nil {
		return nil, err
	}
	return ev, nil
}

// FinishSteers is called after the event pump is drained. A clean Leader yield
// can requeue messages not observed by Pi; terminal/crash paths mark them
// unconfirmed instead and never silently replay them.
func (s *Store) FinishSteers(ctx context.Context, taskID, runID string, requeue, all bool) ([]core.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query := `SELECT id,run_id FROM steer_messages WHERE task_id=? AND status='sent' AND run_id=?`
	args := []any{taskID, runID}
	if all {
		query = `SELECT id,run_id FROM steer_messages WHERE task_id=? AND status IN ('queued','sent')`
		args = []any{taskID}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	type item struct{ id, run string }
	var items []item
	for rows.Next() {
		var m item
		if err = rows.Scan(&m.id, &m.run); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var events []core.Event
	for _, m := range items {
		status := "failed"
		if requeue {
			status = "queued"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE steer_messages SET status=?,run_id='',updated_at=? WHERE id=?`, status, time.Now().UTC(), m.id); err != nil {
			return nil, err
		}
		if !requeue {
			ev, e := steerStatusEventTx(ctx, tx, taskID, m.run, m.id, "failed")
			if e != nil {
				return nil, e
			}
			events = append(events, *ev)
		}
	}
	affected := make([]string, 0, len(events))
	for _, event := range events {
		affected = append(affected, event.TaskID)
	}
	if err = s.commitEvents(ctx, tx, affected...); err != nil {
		return nil, err
	}
	return events, nil
}

// FailRecoveredSteers never replays messages across an application restart.
func (s *Store) FailRecoveredSteers(ctx context.Context) error {
	s.mu.RLock()
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT task_id FROM steer_messages WHERE status IN ('queued','sent')`)
	if err != nil {
		s.mu.RUnlock()
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = s.FinishSteers(ctx, id, "", false, true); err != nil {
			return err
		}
	}
	return nil
}

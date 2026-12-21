package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type SteerRequest struct {
	TargetTaskID  string   `json:"target_task_id,omitempty"`
	TargetRunID   string   `json:"target_run_id,omitempty"`
	Message       string   `json:"message"`
	ExpectedRunID string   `json:"expected_run_id"`
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
}

type SteerReceipt struct {
	TargetTaskID     string `json:"target_task_id,omitempty"`
	RecipientSteerID string `json:"recipient_steer_id,omitempty"`
	ID               string `json:"id"`
	Status           string `json:"status"`
}

// Only a team fanout copy carries the reminder. ACP strips the receipt header,
// so the reminder follows it. Preserve direct and root input byte-for-byte.
func memberSteerReminder(id string) string {
	return "\n\nWithin your assigned scope only; keep all read-only and stop limits. If unrelated, do not change course. After your headline/verdict, add one line [" + id + " applied] with evidence, or replace applied with pending / unaffected / superseded and explain why."
}

func steerWire(id, message string) string { return "[BotsTeam steer " + id + "]\n" + message }

func liveSteerWire(m *store.SteerMessage) string {
	if m.Recipient {
		return steerWire(m.ID+" member", m.Message+memberSteerReminder(m.ID))
	}
	return steerWire(m.ID, m.Message)
}

const steerBatchMarker = "\n\nUser steering received during this task (JSON):\n"

type steerInput struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// Claim pre-existing input before constructing a resumed prompt, so a Leader
// coming back from children sees these instructions on its first model call.
func (e *Engine) appendQueuedSteers(ctx context.Context, taskID, runID, prompt string) (string, error) {
	var batch []steerInput
	for len(batch) < 20 {
		message, err := e.store.ClaimSteer(ctx, taskID, runID)
		if err != nil {
			return "", err
		}
		if message == nil {
			break
		}
		batch = append(batch, steerInput{ID: message.ID, Message: message.Message})
	}
	if len(batch) == 0 {
		return prompt, nil
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	return prompt + steerBatchMarker + string(raw) + e.steerFollowup(ctx, taskID, runID, batch), nil
}

// SteerTask records the user's instruction on the root and, while a Leader is
// waiting for its team, separately queues it for currently active descendants.
// Each recipient is confirmed independently by its own Pi message boundary.
func (e *Engine) SteerTask(ctx context.Context, taskID string, req SteerRequest) (*SteerReceipt, error) {
	if len(req.AttachmentIDs) != 0 {
		return nil, errors.New("attachments cannot be steered into a running task; wait and send a new turn")
	}
	message := strings.TrimSpace(req.Message)
	if message == "" || len(message) > 16000 {
		return nil, errors.New("steering message must be 1-16000 bytes")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	j := e.jobs[taskID]
	if j == nil || j.ctx.Err() != nil {
		return nil, errors.New("this task is no longer active")
	}
	if req.ExpectedRunID != "" && req.ExpectedRunID != j.runID {
		// A resuming Leader starts a new Run of the same root before the UI
		// snapshot refreshes. Steering is owned by the task and claimed by its
		// current Run, so an earlier Run of this task is still the right target.
		owned, err := e.store.RunBelongsToTask(ctx, req.ExpectedRunID, taskID)
		if err != nil {
			return nil, err
		}
		if !owned {
			return nil, errors.New("the active run changed; refresh before steering")
		}
	}
	t, err := e.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t == nil || t.ParentID != "" || t.Loop != nil || t.Kind != "" || e.fencedLocked(t.ProjectID, t.ConversationID) {
		return nil, errors.New("steering requires an active non-Loop root conversation")
	}
	var recipients []store.SteerRecipient
	targetRun := ""
	if req.TargetTaskID != "" || req.TargetRunID != "" {
		child := e.jobs[req.TargetTaskID]
		if t.Mode != core.ModeLeader || child == nil || child.ctx.Err() != nil || child.runID == "" || child.steerBlocked || e.activeRuns[req.TargetTaskID] == nil || req.TargetRunID != "" && req.TargetRunID != child.runID {
			return nil, errors.New("target member is no longer running or its run changed")
		}
		target, err := e.store.GetTaskIdentity(ctx, req.TargetTaskID)
		if err != nil {
			return nil, err
		}
		if target == nil || target.ProjectID != t.ProjectID || target.ConversationID != t.ConversationID {
			return nil, errors.New("target does not belong to this turn")
		}
		targetRun = child.runID
		recipients = []store.SteerRecipient{{ID: core.NewID("steer"), TaskID: target.ID, EmployeeID: target.AssignedEmployeeID}}
	} else if j.phase == "waiting_children" {
		tasks, err := e.store.ListActiveTasksByProject(ctx, t.ProjectID)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]core.Task, len(tasks))
		for _, item := range tasks {
			byID[item.ID] = item
		}
		for _, item := range tasks {
			child := e.jobs[item.ID]
			if item.ParentID == "" || child == nil || child.ctx.Err() != nil || child.runID == "" || e.activeRuns[item.ID] == nil {
				continue
			}
			parent := item.ParentID
			for n := 0; parent != "" && parent != taskID && n < len(tasks); n++ {
				parent = byID[parent].ParentID
			}
			if parent == taskID {
				recipients = append(recipients, store.SteerRecipient{ID: core.NewID("steer"), TaskID: item.ID, EmployeeID: item.AssignedEmployeeID})
			}
		}
		sort.Slice(recipients, func(i, k int) bool { return recipients[i].TaskID < recipients[k].TaskID })
	}
	// QueueSteerFanout writes replay events directly. Hold the participating
	// fences through commit and publication, in stable recipient order.
	runs := []string{j.runID}
	for _, recipient := range recipients {
		runs = append(runs, e.jobs[recipient.TaskID].runID)
	}
	sort.Strings(runs)
	for i, id := range runs {
		if i > 0 && runs[i-1] == id {
			continue
		}
		if f := e.eventFence(id); f != nil {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.flush != nil {
				if err := f.flush(ctx); err != nil {
					return nil, err
				}
			}
		}
	}
	id := core.NewID("steer")
	var events []core.Event
	receipt := &SteerReceipt{ID: id, Status: "queued"}
	if targetRun != "" {
		events, err = e.store.QueueTargetedSteer(ctx, id, taskID, j.runID, message, recipients[0], targetRun)
		receipt.TargetTaskID, receipt.RecipientSteerID = req.TargetTaskID, recipients[0].ID
	} else {
		events, err = e.store.QueueSteerFanout(ctx, id, taskID, j.runID, message, recipients)
	}
	if err != nil {
		return nil, err
	}
	for i := range events {
		e.publishCommittedEvent(&events[i])
	}
	startWorker := func(target *job) {
		target.stuck.reset()
		if !target.steerWorker {
			target.steerWorker = true
			go e.driveSteers(target)
		}
		wakeSteers(target)
	}
	if j.phase == "resting" {
		select {
		case j.persist.wake <- struct{}{}:
		default:
		}
	}
	startWorker(j)
	for _, recipient := range recipients {
		startWorker(e.jobs[recipient.TaskID])
	}
	return receipt, nil
}

func (e *Engine) publishCommittedEvent(ev *core.Event) {
	if ev == nil {
		return
	}
	e.subMu.RLock()
	defer e.subMu.RUnlock()
	for ch := range e.subscribers {
		select {
		case ch <- *ev:
		default:
		}
	}
}

func wakeSteers(j *job) {
	select {
	case j.steerWake <- struct{}{}:
	default:
	}
}

func (e *Engine) wakeRunSteers(taskID, runID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if j := e.jobs[taskID]; j != nil && j.runID == runID && j.steerWorker {
		wakeSteers(j)
	}
}

// A short-lived completion channel serializes the user and nudge workers.
// Teardown closes admission under steerMu and joins without holding either lock.
var steerFlights sync.Map // *job -> chan struct{}, only while claiming/sending

func beginSteerSend(ctx context.Context, j *job) func() {
	done := make(chan struct{})
	for ctx.Err() == nil {
		j.steerMu.Lock()
		active, busy := steerFlights.LoadOrStore(j, done)
		j.steerMu.Unlock()
		if !busy {
			return func() { j.steerMu.Lock(); steerFlights.Delete(j); close(done); j.steerMu.Unlock() }
		}
		select {
		case <-ctx.Done():
			return nil
		case <-active.(chan struct{}):
		}
	}
	return nil
}

func (e *Engine) driveSteers(j *job) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-j.done:
			return
		case <-j.ctx.Done():
			return
		case <-j.steerWake:
		case <-ticker.C:
		}
		// A coalesced wake can represent multiple committed messages.
		for e.sendNextSteer(j) {
		}
	}
}

func (e *Engine) sendNextSteer(j *job) bool {
	finish := beginSteerSend(j.ctx, j)
	if finish == nil {
		return false
	}
	defer finish()
	e.mu.Lock()
	client, runID := e.activeRuns[j.taskID], j.runID
	valid := func() bool {
		return e.jobs[j.taskID] == j && !j.steerBlocked && j.ctx.Err() == nil && j.runID == runID && e.activeRuns[j.taskID] == client
	}
	ready := valid()
	e.mu.Unlock()
	if !ready || client == nil || runID == "" || !client.SteeringActive() {
		return false
	}
	ctx, cancel := context.WithTimeout(j.ctx, 3*time.Second)
	defer cancel()
	message, err := e.store.ClaimSteer(ctx, j.taskID, runID)
	if err == nil && message == nil {
		return false
	}
	e.mu.Lock()
	ready = valid()
	e.mu.Unlock()
	if !ready {
		return false
	}
	if err == nil {
		// The durable sent transition precedes the RPC. Even a lost ACK is never
		// retried until a clean yielded attempt drains its exact boundaries.
		err = ctx.Err()
		if err == nil {
			err = client.Steer(ctx, liveSteerWire(message))
		}
	}
	if err == nil {
		return true
	}
	e.mu.Lock()
	if !valid() {
		e.mu.Unlock()
		return false
	}
	j.steerBlocked = true
	j.steerBlockedID, j.steerBlockedRun = "", ""
	if message != nil {
		j.steerBlockedID, j.steerBlockedRun = message.ID, runID
	}
	e.mu.Unlock()
	if message != nil {
		check, stop := e.cleanupContext()
		confirmed, checkErr := e.store.GetSteer(check, message.ID)
		stop()
		if checkErr == nil && confirmed != nil && confirmed.Status == "delivered" && confirmed.RunID == runID {
			e.unblockConfirmedSteer(j.taskID, runID, message.ID)
		}
	}
	return false
}

func (e *Engine) blockSteers(j *job) {
	j.steerMu.Lock()
	e.mu.Lock()
	j.steerBlocked = true
	j.steerBlockedID, j.steerBlockedRun = "", ""
	e.mu.Unlock()
	active, busy := steerFlights.Load(j)
	j.steerMu.Unlock()
	if busy {
		<-active.(chan struct{})
	}
}
func (e *Engine) enableSteers(j *job) {
	e.mu.Lock()
	j.steerBlocked = false
	j.steerBlockedID, j.steerBlockedRun = "", ""
	if j.steerWorker {
		wakeSteers(j)
	}
	e.mu.Unlock()
}

// Only the exact confirmed uncertain RPC can release its own block. Attempt
// teardown clears the identity, so a late event cannot reopen a closed run.
func (e *Engine) unblockConfirmedSteer(taskID, runID, id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.jobs[taskID]
	if j != nil && j.ctx.Err() == nil && j.runID == runID && j.steerBlocked && j.steerBlockedRun == runID && j.steerBlockedID == id {
		j.steerBlocked = false
		j.steerBlockedID, j.steerBlockedRun = "", ""
		wakeSteers(j)
	}
}

func (e *Engine) finishAttemptSteers(ctx context.Context, taskID, runID string, requeue bool) error {
	events, err := e.store.FinishSteers(ctx, taskID, runID, requeue, false)
	for i := range events {
		e.publishCommittedEvent(&events[i])
	}
	return err
}
func (e *Engine) failOutstandingSteers(ctx context.Context, taskID string) error {
	events, err := e.store.FinishSteers(ctx, taskID, "", false, true)
	for i := range events {
		e.publishCommittedEvent(&events[i])
	}
	return err
}

func steerUserText(raw []byte) string {
	var ev struct {
		Message struct {
			Role    string                        `json:"role"`
			Content []struct{ Type, Text string } `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Message.Role != "user" || len(ev.Message.Content) != 1 || ev.Message.Content[0].Type != "text" {
		return ""
	}
	return ev.Message.Content[0].Text
}

// observeSteer only accepts a Pi user-message boundary containing our exact
// unpredictable ID and original text, in the same task/run that was claimed.
func (e *Engine) observeSteer(taskID, runID string, raw []byte) error {
	return e.observeSteerText(taskID, runID, steerUserText(raw))
}

func (e *Engine) observeSteerText(taskID, runID, text string) error {
	if text == "" {
		return nil
	}
	var inputs []steerInput
	if prefix, ok := strings.CutPrefix(text, "[BotsTeam steer "); ok {
		header, message, found := strings.Cut(prefix, "]\n")
		id, kind, tagged := strings.Cut(header, " ")
		if tagged {
			if len(id) > 64 || kind != "member" {
				return nil
			}
			var ok bool
			message, ok = strings.CutSuffix(message, memberSteerReminder(id))
			if !ok {
				return nil
			}
		}
		if found {
			inputs = append(inputs, steerInput{ID: id, Message: message})
		}
	} else if at := strings.LastIndex(text, steerBatchMarker); at >= 0 {
		if json.NewDecoder(strings.NewReader(text[at+len(steerBatchMarker):])).Decode(&inputs) != nil || len(inputs) > 20 {
			return nil
		}
	}
	ctx, cancel := e.cleanupContext()
	defer cancel()
	for _, input := range inputs {
		if !strings.HasPrefix(input.ID, "steer_") || len(input.ID) > 64 {
			continue
		}
		recorded, err := e.store.DeliverSteer(ctx, taskID, runID, input.ID, input.Message)
		if err != nil {
			return fmt.Errorf("record steering delivery: %w", err)
		}
		if recorded != nil {
			e.unblockConfirmedSteer(taskID, runID, input.ID)
			e.mu.Lock()
			if j := e.jobs[taskID]; j != nil && j.runID == runID {
				j.stuck.reset()
			}
			e.mu.Unlock()
		}
		e.publishCommittedEvent(recorded)
	}
	return nil
}

// A single attempt-scoped worker serializes with live user steering. Never
// wait for an RPC from the reliable event subscriber that must drain its reply.
func (e *Engine) startStuckWorker(j *job, runID string, d *StuckDetector) func() {
	ctx, cancel := context.WithCancel(j.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case wire := <-d.nudges:
				finish := beginSteerSend(ctx, j)
				if finish == nil {
					return
				}
				e.mu.Lock()
				client := e.activeRuns[j.taskID]
				valid := e.jobs[j.taskID] == j && j.runID == runID && j.stuck == d && !j.steerBlocked
				e.mu.Unlock()
				if valid && ctx.Err() == nil && client != nil && client.SteeringActive() && d.current(wire) {
					rpc, stop := context.WithTimeout(ctx, 3*time.Second)
					_ = client.Steer(rpc, wire) // Even a lost ACK can be followed by a confirmed message_end.
					stop()
				}
				finish()
			}
		}
	}()
	return func() { cancel(); <-done }
}

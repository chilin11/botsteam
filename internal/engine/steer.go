package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

type SteerRequest struct {
	Message       string `json:"message"`
	ExpectedRunID string `json:"expected_run_id"`
}

type SteerReceipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func steerWire(id, message string) string { return "[BotsTeam steer " + id + "]\n" + message }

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
	return prompt + steerBatchMarker + string(raw), nil
}

// SteerTask sends only to the observed root task. No child is stopped or
// redirected. Persist the chat event before acknowledging and never retry an
// uncertain RPC. Waiting Leaders keep their queued messages until resumption.
func (e *Engine) SteerTask(ctx context.Context, taskID string, req SteerRequest) (*SteerReceipt, error) {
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
	id := core.NewID("steer")
	ev, err := e.store.QueueSteer(ctx, id, taskID, j.runID, message)
	if err != nil {
		return nil, err
	}
	e.publishSteer(ev)
	if !j.steerWorker {
		j.steerWorker = true
		go e.driveSteers(j)
	}
	return &SteerReceipt{ID: id, Status: "queued"}, nil
}

func (e *Engine) publishSteer(ev *core.Event) {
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

func (e *Engine) driveSteers(j *job) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-j.done:
			return
		case <-j.ctx.Done():
			return
		case <-ticker.C:
		}
		j.steerMu.Lock()
		e.mu.Lock()
		valid := e.jobs[j.taskID] == j && !j.steerBlocked && j.ctx.Err() == nil && j.phase == "running"
		client, runID := e.activeRuns[j.taskID], j.runID
		e.mu.Unlock()
		if !valid || client == nil || runID == "" || !client.SteeringActive() {
			j.steerMu.Unlock()
			continue
		}
		ctx, cancel := context.WithTimeout(j.ctx, 3*time.Second)
		message, err := e.store.ClaimSteer(ctx, j.taskID, runID)
		if err == nil && message != nil {
			// A failed/timeout RPC can still have been delivered. The event pump
			// decides; never submit it twice until a clean yielded attempt drains.
			err = client.Steer(ctx, steerWire(message.ID, message.Message))
		}
		cancel()
		if err != nil {
			e.mu.Lock()
			j.steerBlocked = true
			e.mu.Unlock()
		}
		j.steerMu.Unlock()
	}
}

func (e *Engine) blockSteers(j *job) {
	j.steerMu.Lock()
	e.mu.Lock()
	j.steerBlocked = true
	e.mu.Unlock()
	j.steerMu.Unlock()
}
func (e *Engine) enableSteers(j *job) {
	e.mu.Lock()
	j.steerBlocked = false
	e.mu.Unlock()
}

func (e *Engine) finishAttemptSteers(ctx context.Context, taskID, runID string, requeue bool) error {
	events, err := e.store.FinishSteers(ctx, taskID, runID, requeue, false)
	for i := range events {
		e.publishSteer(&events[i])
	}
	return err
}
func (e *Engine) failOutstandingSteers(ctx context.Context, taskID string) error {
	events, err := e.store.FinishSteers(ctx, taskID, "", false, true)
	for i := range events {
		e.publishSteer(&events[i])
	}
	return err
}

// observeSteer only accepts a Pi user-message boundary containing our exact
// unpredictable ID and original text, in the same task/run that was claimed.
func (e *Engine) observeSteer(taskID, runID string, raw []byte) error {
	var ev struct {
		Message struct {
			Role    string                        `json:"role"`
			Content []struct{ Type, Text string } `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Message.Role != "user" || len(ev.Message.Content) != 1 || ev.Message.Content[0].Type != "text" {
		return nil
	}
	text := ev.Message.Content[0].Text
	var inputs []steerInput
	if prefix, ok := strings.CutPrefix(text, "[BotsTeam steer "); ok {
		id, message, found := strings.Cut(prefix, "]\n")
		if found {
			inputs = append(inputs, steerInput{ID: id, Message: message})
		}
	} else if at := strings.LastIndex(text, steerBatchMarker); at >= 0 {
		if json.Unmarshal([]byte(text[at+len(steerBatchMarker):]), &inputs) != nil || len(inputs) > 20 {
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
		e.publishSteer(recorded)
	}
	return nil
}

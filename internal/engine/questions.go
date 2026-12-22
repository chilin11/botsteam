package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

var ErrQuestionInactive = errors.New("question or its Run is no longer active")

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}
type QuestionInput struct {
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options"`
}
type QuestionAnswer struct {
	ChoiceIndex *int   `json:"choice_index,omitempty"`
	Label       string `json:"label,omitempty"`
	Text        string `json:"text,omitempty"`
	Cancelled   bool   `json:"cancelled,omitempty"`
}
type UserQuestion struct {
	ID             string           `json:"id"`
	TaskID         string           `json:"task_id"`
	RunID          string           `json:"run_id"`
	ProjectID      string           `json:"project_id"`
	EmployeeID     string           `json:"employee_id"`
	ConversationID string           `json:"conversation_id,omitempty"`
	Channel        string           `json:"channel"`
	ParentID       string           `json:"parent_id,omitempty"`
	Question       string           `json:"question"`
	Options        []QuestionOption `json:"options"`
	Status         string           `json:"status"`
	Answer         *QuestionAnswer  `json:"answer,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
}
type pendingQuestion struct {
	view                UserQuestion
	callID, fingerprint string
	previousPhase       string
	done                chan struct{}
}

func normalizeQuestion(input QuestionInput) (QuestionInput, error) {
	input.Question = strings.TrimSpace(input.Question)
	if input.Question == "" || utf8.RuneCountInString(input.Question) > 1200 || len(input.Options) < 2 || len(input.Options) > 6 {
		return input, errors.New("question and 2–6 bounded options required")
	}
	input.Options = append([]QuestionOption(nil), input.Options...)
	seen := map[string]bool{}
	for i := range input.Options {
		o := &input.Options[i]
		o.Label, o.Description = strings.TrimSpace(o.Label), strings.TrimSpace(o.Description)
		key := strings.ToLower(o.Label)
		if o.Label == "" || utf8.RuneCountInString(o.Label) > 200 || utf8.RuneCountInString(o.Description) > 600 || seen[key] {
			return input, errors.New("options need unique nonempty labels and bounded descriptions")
		}
		seen[key] = true
	}
	raw, _ := json.Marshal(input)
	if len(raw) > 16*1024 {
		return input, errors.New("question exceeds 16 KiB")
	}
	return input, nil
}
func questionCopy(q UserQuestion) UserQuestion {
	q.Options = append([]QuestionOption(nil), q.Options...)
	if q.Answer != nil {
		a := *q.Answer
		if a.ChoiceIndex != nil {
			i := *a.ChoiceIndex
			a.ChoiceIndex = &i
		}
		q.Answer = &a
	}
	return q
}
func (e *Engine) questionRunLocked(taskID, runID string) *job {
	j := e.jobs[taskID]
	if j == nil || j.runID != runID || j.questionsClosed || runID == "" || j.ctx.Err() != nil || e.closed {
		return nil
	}
	return j
}
func (e *Engine) questionPhaseLocked(ctx context.Context, j *job, phase string) {
	j.phase = phase
	e.signalLocked()
	raw, _ := json.Marshal(map[string]string{"phase": phase})
	_ = e.emit(ctx, j.taskID, j.runID, "task_phase", string(raw))
}

// CreateQuestion is idempotent for the actual Go-owned Run and Pi call ID. It
// records data only; an answer is never a file/shell capability grant. Loop and
// Persist runs get autoAnswer at once instead of waiting for the user.
func (e *Engine) CreateQuestion(ctx context.Context, taskID, runID, callID string, input QuestionInput) (*UserQuestion, error) {
	input, err := normalizeQuestion(input)
	if err != nil || callID == "" || len(callID) > 256 {
		return nil, errors.New("valid question and tool call identity required")
	}
	task, err := e.store.GetTask(ctx, taskID)
	if err != nil || task == nil {
		return nil, ErrQuestionInactive
	}
	auto := e.AutoApproveTask(ctx, task)
	raw, _ := json.Marshal(input)
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.questionRunLocked(taskID, runID)
	if j == nil {
		return nil, ErrQuestionInactive
	}
	count := 0
	for _, pending := range e.questions {
		if pending.view.RunID != runID {
			continue
		}
		count++
		if pending.callID == callID {
			if pending.fingerprint != string(raw) {
				return nil, errors.New("question call ID already has different options")
			}
			view := questionCopy(pending.view)
			return &view, nil
		}
		if pending.view.Status == "pending" {
			return nil, errors.New("wait for this Run's pending question before asking another")
		}
	}
	if count >= 32 || len(e.questions) >= 256 {
		return nil, errors.New("question budget exceeded")
	}
	view := UserQuestion{ID: core.NewID("question"), TaskID: taskID, RunID: runID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, ConversationID: task.ConversationID, Channel: task.Channel, ParentID: task.ParentID, Question: input.Question, Options: input.Options, Status: "pending", CreatedAt: time.Now().UTC()}
	event := "question_pending"
	if auto {
		event, view.Status, view.Answer = "question_answered", "answered", &QuestionAnswer{Text: autoAnswer}
	}
	payload, _ := json.Marshal(view)
	if err := e.emit(ctx, taskID, runID, event, string(payload)); err != nil {
		return nil, err
	}
	if e.questions == nil {
		e.questions = map[string]*pendingQuestion{}
	}
	e.questions[view.ID] = &pendingQuestion{view: view, callID: callID, fingerprint: string(raw), previousPhase: j.phase, done: make(chan struct{})}
	if auto {
		close(e.questions[view.ID].done)
	} else {
		e.questionPhaseLocked(ctx, j, "waiting_input")
	}
	copy := questionCopy(view)
	return &copy, nil
}

// Polling is bounded per HTTP request, not per human decision. The Pi tool keeps
// waiting across polls without making another model request or ending the turn.
func (e *Engine) PollQuestion(ctx context.Context, taskID, runID, callID, id string) (*UserQuestion, error) {
	e.mu.Lock()
	pending := e.questions[id]
	if e.questionRunLocked(taskID, runID) == nil || pending == nil || pending.view.TaskID != taskID || pending.view.RunID != runID || pending.callID != callID {
		e.mu.Unlock()
		return nil, ErrQuestionInactive
	}
	done := pending.done
	e.mu.Unlock()
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
	case <-timer.C:
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.questionRunLocked(taskID, runID) == nil || e.questions[id] != pending {
		return nil, ErrQuestionInactive
	}
	view := questionCopy(pending.view)
	return &view, nil
}
func (e *Engine) PendingQuestions(projectID string) []UserQuestion {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []UserQuestion{}
	for _, pending := range e.questions {
		q := pending.view
		if q.ProjectID == projectID && q.Status == "pending" && e.questionRunLocked(q.TaskID, q.RunID) != nil {
			out = append(out, questionCopy(q))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// QuestionReference exposes only live identities across projects, not prompt
// or answer content. PendingQuestions remains an exact project query.
type QuestionReference struct {
	ID, TaskID, RunID string
}

func (e *Engine) PendingQuestionReferences() ([]QuestionReference, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.initErr != nil {
		return nil, e.initErr
	}
	if e.closed {
		return nil, ErrClosed
	}
	out := []QuestionReference{}
	for _, pending := range e.questions {
		q := pending.view
		if q.Status == "pending" && e.questionRunLocked(q.TaskID, q.RunID) != nil {
			out = append(out, QuestionReference{ID: q.ID, TaskID: q.TaskID, RunID: q.RunID})
		}
	}
	return out, nil
}

func (e *Engine) ResolveQuestion(ctx context.Context, id, taskID, runID string, answer QuestionAnswer) (*UserQuestion, error) {
	answer.Text = strings.TrimSpace(answer.Text)
	if answer.Label != "" || utf8.RuneCountInString(answer.Text) > 2000 {
		return nil, errors.New("bounded answer required; option labels are server-owned")
	}
	kinds := 0
	if answer.ChoiceIndex != nil {
		kinds++
	}
	if answer.Text != "" {
		kinds++
	}
	if answer.Cancelled {
		kinds++
	}
	if kinds != 1 {
		return nil, errors.New("choose exactly one option, custom answer, or cancellation")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.questionRunLocked(taskID, runID)
	pending := e.questions[id]
	if j == nil || pending == nil || pending.view.TaskID != taskID || pending.view.RunID != runID {
		return nil, ErrQuestionInactive
	}
	if answer.ChoiceIndex != nil {
		i := *answer.ChoiceIndex
		if i < 0 || i >= len(pending.view.Options) {
			return nil, errors.New("option index is outside this question")
		}
		answer.Label = pending.view.Options[i].Label
	}
	if pending.view.Status != "pending" {
		a, _ := json.Marshal(pending.view.Answer)
		b, _ := json.Marshal(answer)
		if string(a) != string(b) {
			return nil, errors.New("question already has a different answer")
		}
		view := questionCopy(pending.view)
		return &view, nil
	}
	view := questionCopy(pending.view)
	view.Status, view.Answer = "answered", &answer
	raw, _ := json.Marshal(view)
	if err := e.emit(ctx, taskID, runID, "question_answered", string(raw)); err != nil {
		return nil, err
	}
	pending.view = questionCopy(view)
	close(pending.done)
	if j.phase == "waiting_input" {
		phase := pending.previousPhase
		if phase == "" {
			phase = "running"
		}
		e.questionPhaseLocked(ctx, j, phase)
	}
	copy := questionCopy(view)
	return &copy, nil
}
func (e *Engine) cancelRunQuestions(taskID, runID string) {
	ctx, cancel := e.cleanupContext()
	defer cancel()
	e.mu.Lock()
	defer e.mu.Unlock()
	if j := e.jobs[taskID]; j != nil && j.runID == runID {
		j.questionsClosed = true
	}
	for id, pending := range e.questions {
		if pending.view.TaskID != taskID || pending.view.RunID != runID {
			continue
		}
		if pending.view.Status == "pending" {
			pending.view.Status = "cancelled"
			close(pending.done)
			raw, _ := json.Marshal(pending.view)
			_ = e.emit(ctx, taskID, runID, "question_cancelled", string(raw))
		}
		delete(e.questions, id)
	}
}

// AbandonQuestion retires a tool that cannot continue waiting. It is not a user
// answer and cannot manufacture consent; another tool call cannot retire it.
func (e *Engine) AbandonQuestion(ctx context.Context, taskID, runID, callID, id string) (*UserQuestion, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.questionRunLocked(taskID, runID)
	pending := e.questions[id]
	if j == nil || pending == nil || pending.view.TaskID != taskID || pending.view.RunID != runID || pending.callID != callID {
		return nil, ErrQuestionInactive
	}
	if pending.view.Status == "pending" {
		view := questionCopy(pending.view)
		view.Status = "cancelled"
		raw, _ := json.Marshal(view)
		if err := e.emit(ctx, taskID, runID, "question_cancelled", string(raw)); err != nil {
			return nil, err
		}
		pending.view = view
		close(pending.done)
		if j.phase == "waiting_input" {
			e.questionPhaseLocked(ctx, j, pending.previousPhase)
		}
	}
	view := questionCopy(pending.view)
	return &view, nil
}

// acpAsker binds askACP to one Run for piruntime.Config.ACPAsk.
func (e *Engine) acpAsker(taskID, runID string) func(context.Context, string, piruntime.ACPQuestion) (piruntime.ACPAnswer, error) {
	return func(ctx context.Context, callID string, q piruntime.ACPQuestion) (piruntime.ACPAnswer, error) {
		return e.askACP(ctx, taskID, runID, callID, q)
	}
}

// askACP routes one native Antigravity question through the same flow as Pi's
// ask_user and waits for the user. A stopped turn retires the question; the
// answer is data only, never a permission grant.
func (e *Engine) askACP(ctx context.Context, taskID, runID, callID string, q piruntime.ACPQuestion) (piruntime.ACPAnswer, error) {
	cancelled := piruntime.ACPAnswer{Choice: -1, Cancelled: true}
	input := QuestionInput{Question: q.Question}
	for _, o := range q.Options {
		input.Options = append(input.Options, QuestionOption{Label: o.Label, Description: o.Description})
	}
	view, err := e.CreateQuestion(ctx, taskID, runID, callID, input)
	if err != nil {
		return cancelled, err
	}
	e.mu.Lock()
	pending := e.questions[view.ID]
	e.mu.Unlock()
	if pending == nil {
		return cancelled, ErrQuestionInactive
	}
	select {
	case <-pending.done:
	case <-ctx.Done():
		cleanup, cancel := e.cleanupContext()
		_, _ = e.AbandonQuestion(cleanup, taskID, runID, callID, view.ID)
		cancel()
		return cancelled, ctx.Err()
	}
	e.mu.Lock()
	final := questionCopy(pending.view)
	e.mu.Unlock()
	a := final.Answer
	switch {
	case final.Status != "answered" || a == nil || a.Cancelled:
		return cancelled, nil
	case a.ChoiceIndex != nil:
		return piruntime.ACPAnswer{Choice: *a.ChoiceIndex}, nil
	default:
		return piruntime.ACPAnswer{Choice: -1, Text: a.Text}, nil
	}
}

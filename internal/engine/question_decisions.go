package engine

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"botsteam/internal/core"
)

// Only confirmed user decisions are transferred. A failed/abandoned transport
// is not a user's cancellation. Keep each decision whole, never clip a constraint.
type questionDecision struct {
	EventID    int64          `json:"event_id"`
	QuestionID string         `json:"question_id"`
	RunID      string         `json:"run_id"`
	Question   string         `json:"question"`
	Answer     QuestionAnswer `json:"answer"`
}
type questionDecisionPage struct {
	Decisions []questionDecision `json:"user_decisions"`
	Next      int64              `json:"next_question_event_id,omitempty"`
}

func (e *Engine) questionDecisions(ctx context.Context, taskID string, afterID int64) (questionDecisionPage, error) {
	page := questionDecisionPage{Decisions: []questionDecision{}}
	events, err := e.store.QuestionAnswers(ctx, taskID, afterID, 33)
	if err != nil {
		return page, err
	}
	used := 2
	for i, event := range events {
		var q UserQuestion
		if json.Unmarshal([]byte(event.Payload), &q) != nil || q.ID == "" || q.TaskID != taskID || q.RunID != event.RunID || q.Status != "answered" || q.Answer == nil {
			return page, errors.New("cannot restore a persisted user decision")
		}
		decision := questionDecision{EventID: event.ID, QuestionID: q.ID, RunID: q.RunID, Question: q.Question, Answer: *q.Answer}
		raw, _ := json.Marshal(decision)
		if len(raw)+2 > 32*1024 {
			return page, errors.New("persisted user decision exceeds the retrieval budget")
		}
		if i == 32 || used+len(raw)+1 > 32*1024 {
			page.Next = page.Decisions[len(page.Decisions)-1].EventID
			break
		}
		used += len(raw) + 1
		page.Decisions = append(page.Decisions, decision)
	}
	return page, nil
}

func (e *Engine) takeoverPacket(ctx context.Context, rows []core.Task, control *core.TaskControl) ([]leaderTakeover, []string, error) {
	decisions, partial := map[string]questionDecisionPage{}, map[string]int{}
	for _, child := range leaderTakeoverCandidates(rows, control) {
		page, err := e.questionDecisions(ctx, child.ID, 0)
		if err != nil {
			return nil, nil, err
		}
		decisions[child.ID] = page
		streamed, err := e.store.GetTaskStreamedText(ctx, child.ID)
		if err != nil {
			return nil, nil, err
		}
		if streamed != nil {
			partial[child.ID] = utf8.RuneCountInString(streamed.Text)
		}
	}
	work, omitted := leaderTakeoverPacket(rows, control, decisions, partial)
	return work, omitted, nil
}

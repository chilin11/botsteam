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
	Detail     string         `json:"selected_description,omitempty"`
}
type questionDecisionPage struct {
	Decisions []questionDecision `json:"user_decisions"`
	Next      int64              `json:"next_question_event_id,omitempty"`
}

func answeredQuestion(taskID string, event core.Event) (*questionDecision, error) {
	var q UserQuestion
	if json.Unmarshal([]byte(event.Payload), &q) != nil || q.ID == "" || q.TaskID != taskID || q.RunID != event.RunID || q.Status != "answered" || q.Answer == nil {
		return nil, errors.New("cannot restore a persisted user decision")
	}
	a := q.Answer
	decision := &questionDecision{EventID: event.ID, QuestionID: q.ID, RunID: q.RunID, Question: q.Question, Answer: *a}
	if i := a.ChoiceIndex; i != nil {
		if a.Cancelled || a.Text != "" || *i < 0 || *i >= len(q.Options) || a.Label == "" || q.Options[*i].Label != a.Label {
			return nil, errors.New("cannot safely restore a mismatched task choice")
		}
		decision.Detail = q.Options[*i].Description
	} else if a.Label != "" || a.Cancelled == (a.Text != "") {
		return nil, errors.New("cannot restore an ambiguous task answer")
	} else if a.Text == autoAnswer {
		return nil, nil
	}
	return decision, nil
}

func (e *Engine) questionDecisions(ctx context.Context, taskID string, afterID int64) (questionDecisionPage, error) {
	page := questionDecisionPage{Decisions: []questionDecision{}}
	events, err := e.store.QuestionAnswers(ctx, taskID, afterID, 33)
	if err != nil {
		return page, err
	}
	used := 2
	for i, event := range events {
		if i == 32 {
			page.Next = events[i-1].ID
			break
		}
		decision, err := answeredQuestion(taskID, event)
		if err != nil {
			return page, err
		}
		if decision == nil {
			continue
		}
		raw, _ := json.Marshal(decision)
		cost := len(raw)
		if len(page.Decisions) > 0 {
			cost++
		}
		if used+cost > 32*1024 {
			if len(page.Decisions) == 0 {
				return page, errors.New("persisted user decision exceeds the retrieval budget")
			}
			page.Next = events[i-1].ID
			break
		}
		used += cost
		page.Decisions = append(page.Decisions, *decision)
	}
	return page, nil
}

func (e *Engine) takeoverPacket(ctx context.Context, rows []core.Task, control *core.TaskControl) ([]leaderTakeover, []string, error) {
	decisions, outputs := map[string]questionDecisionPage{}, map[string]takeoverOutput{}
	for _, child := range leaderTakeoverCandidates(rows, control) {
		page, err := e.questionDecisions(ctx, child.ID, 0)
		if err != nil {
			return nil, nil, err
		}
		decisions[child.ID] = page
		if page.Next != 0 {
			continue
		}
		reply, streamed, err := e.store.FailedTaskOutput(ctx, child.ID)
		if err != nil {
			return nil, nil, err
		}
		if reply {
			outputs[child.ID] = takeoverOutput{ReplyAvailable: true}
		} else if streamed != nil {
			outputs[child.ID] = takeoverOutput{PartialOutputChars: utf8.RuneCountInString(streamed.Text)}
		}
	}
	work, omitted := leaderTakeoverPacket(rows, control, decisions, outputs)
	return work, omitted, nil
}

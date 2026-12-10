package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const taskReplyPageDefault = 6000
const taskReplyPageMax = 8000

type runtimeRunKey struct{}

// WithRuntimeRun binds delivery receipts to the host-authenticated tool caller.
func WithRuntimeRun(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, runtimeRunKey{}, runID)
}

// Full replies belong to a chat, not a whole project. Legacy tasks without a
// conversation ID use actual parent/sibling identity (or the same direct Bot).
func sameReplyConversation(caller, target *core.Task) bool {
	if caller.ProjectID != target.ProjectID || caller.Channel != target.Channel {
		return false
	}
	if caller.ConversationID != "" || target.ConversationID != "" {
		return caller.ConversationID != "" && caller.ConversationID == target.ConversationID
	}
	if caller.ID == target.ID || target.ParentID == caller.ID || caller.ParentID == target.ID || caller.ParentID != "" && caller.ParentID == target.ParentID {
		return true
	}
	return caller.ParentID == "" && target.ParentID == "" && caller.Mode == core.ModeDirect && target.Mode == core.ModeDirect && caller.AssignedEmployeeID == target.AssignedEmployeeID
}

func (e *Engine) taskResult(ctx context.Context, caller *core.Task, args json.RawMessage) (any, error) {
	var req struct {
		TaskID               string `json:"task_id"`
		QuestionAfterEventID int64  `json:"question_after_event_id,omitempty"`
		ReplyOffset          int    `json:"reply_offset,omitempty"`
		ReplyLimit           int    `json:"reply_limit,omitempty"`
		ReplyOnly            bool   `json:"reply_only,omitempty"`
	}
	if err := decodeArgs(args, &req); err != nil {
		return nil, err
	}
	if req.TaskID == "" {
		return nil, errors.New("task_id required")
	}
	if req.ReplyOffset < 0 || req.ReplyLimit < 0 || req.ReplyLimit > taskReplyPageMax {
		return nil, errors.New("invalid reply_offset or reply_limit (maximum 8000 characters)")
	}
	if req.ReplyLimit == 0 {
		req.ReplyLimit = taskReplyPageDefault
	}
	target, err := e.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, fmt.Errorf("task %s not found", req.TaskID)
	}
	if target.ProjectID != caller.ProjectID {
		return nil, errors.New("cannot inspect task from another project")
	}
	if req.ReplyOnly {
		return e.dependencyReplyPage(ctx, caller, target, req.ReplyOffset, req.ReplyLimit)
	}
	// Keep the existing bounded project-history metadata contract; unlike that
	// summary, the new full-text path must pass the conversation fence.
	result := map[string]any{
		"task_id": target.ID, "status": target.Status, "result_summary": target.ResultSummary,
		"result_summary_truncated": strings.HasSuffix(target.ResultSummary, "\n[bounded]"),
		"handoff":                  target.Handoff, "control": target.Control,
		"reply_available": false, "reply_complete": false, "reply_source": "unavailable",
		"trust": "model_reported_unverified",
	}
	switch {
	case !sameReplyConversation(caller, target):
		result["reply_unavailable_reason"] = "outside_conversation"
	case !store.Terminal(target.Status):
		result["reply_unavailable_reason"] = "not_terminal"
	default:
		// Command receipts are private to this chat/team, independent of whether
		// the model supplied a final reply (including failed/cancelled Runs).
		events, write, clipped, err := e.store.RecentCommandEvents(ctx, target)
		if err != nil {
			return nil, err
		}
		result["command_evidence"] = commandEvidenceFrom(events, write, clipped)
		reply, err := e.store.GetTaskFinalReply(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		if reply == nil {
			result["reply_unavailable_reason"] = "no_saved_final_reply"
			// Exact captured text outranks a delta preview, but neither is
			// a verified delivery. This is not the dependency-only API.
			source := "streamed_text_unverified"
			partial, err := e.store.GetTaskUnconfirmedReply(ctx, target.ID)
			if err != nil {
				return nil, err
			}
			if partial != nil {
				source = "captured_message_end_unconfirmed"
				result["outcome"] = "completion_unconfirmed"
				result["reply_unavailable_reason"] = "completion_unconfirmed"
			} else {
				partial, err = e.store.GetTaskStreamedText(ctx, target.ID)
				if err != nil {
					return nil, err
				}
			}
			if partial != nil {
				page, err := replyPage(partial.Text, req.ReplyOffset, req.ReplyLimit)
				if err != nil {
					return nil, err
				}
				result["partial_output_available"], result["partial_output_source"] = true, source
				result["partial_output"], result["partial_output_offset"] = page.text, req.ReplyOffset
				result["partial_output_complete"], result["next_reply_offset"] = page.complete, page.next
				result["partial_output_total_chars"], result["partial_output_run_id"] = page.total, partial.RunID
				result["partial_output_clipped"] = partial.Truncated
			}
		} else {
			page, err := replyPage(reply.Text, req.ReplyOffset, req.ReplyLimit)
			if err != nil {
				return nil, err
			}
			result["reply_available"], result["reply_source"] = true, "terminal_event"
			result["reply"], result["reply_offset"] = page.text, req.ReplyOffset
			result["reply_complete"], result["reply_truncated"], result["next_reply_offset"] = page.complete, !page.complete, page.next
			result["reply_total_chars"], result["reply_total_bytes"] = page.total, len(reply.Text)
			result["reply_event_id"], result["reply_run_id"] = reply.EventID, reply.RunID
		}
	}
	// User choices and full original briefs retain their actual-parent fence.
	if target.ParentID == caller.ID {
		page, err := e.questionDecisions(ctx, target.ID, req.QuestionAfterEventID)
		if err != nil {
			return nil, err
		}
		result["user_decisions"], result["next_question_event_id"] = page.Decisions, page.Next
		result["question_decisions_complete"] = page.Next == 0
		result["title"], result["description"] = target.Title, target.Description
		result["dependency_task_ids"], result["input_handoff"] = target.DependencyTaskIDs, target.InputHandoff
	}
	return result, nil
}

// dependencyReplyPage is an optional lookup; task briefs already carry full replies.
func (e *Engine) dependencyReplyPage(ctx context.Context, caller, target *core.Task, offset, limit int) (any, error) {
	if !slices.Contains(caller.DependencyTaskIDs, target.ID) || caller.ParentID == "" || target.ParentID != caller.ParentID || !sameReplyConversation(caller, target) || target.Status != core.TaskCompleted {
		return nil, errors.New("only a declared and completed upstream delivery can be read here")
	}
	reply, err := e.store.GetTaskFinalReply(ctx, target.ID)
	if err != nil {
		return nil, err
	}
	if reply == nil || reply.Text == "" {
		return map[string]any{"task_id": target.ID, "reply_available": false, "reply_complete": false, "reply_unavailable_reason": "no_saved_final_reply"}, nil
	}
	page, err := replyPage(reply.Text, offset, limit)
	if err != nil {
		return nil, err
	}
	// Count escaped JSON bytes too: ACP's native wrapper can clip large tool output.
	const pageTextBudget = 6 << 10
	if raw, _ := json.Marshal(page.text); len(raw) > pageTextBudget {
		chars := []rune(page.text)
		count := sort.Search(len(chars)+1, func(n int) bool {
			chunk, _ := json.Marshal(string(chars[:n]))
			return len(chunk) > pageTextBudget
		}) - 1
		page.text, page.complete, page.next = string(chars[:count]), false, offset+count
	}
	end := page.next
	if page.complete {
		end = page.total
	}
	// Audit only the returned range and source revision, never copy its text.
	runID, _ := ctx.Value(runtimeRunKey{}).(string)
	if runID != "" {
		meta, _ := json.Marshal(map[string]any{"source_task_id": target.ID, "reply_event_id": reply.EventID, "from": offset, "to": end, "total": page.total, "reply_complete": page.complete})
		if err := e.emit(ctx, caller.ID, runID, "dependency_reply_page", string(meta)); err != nil {
			return nil, err
		}
	}
	return map[string]any{"task_id": target.ID, "reply_available": true, "reply_source": "terminal_event", "reply": page.text, "reply_offset": offset, "reply_complete": page.complete, "next_reply_offset": page.next, "reply_total_chars": page.total, "reply_event_id": reply.EventID}, nil
}

type textPage struct {
	text        string
	complete    bool
	next, total int
}

// replyPage pages by Unicode characters; next is 0 once the text is complete.
func replyPage(text string, offset, limit int) (textPage, error) {
	chars := []rune(text)
	if offset > len(chars) {
		return textPage{}, errors.New("reply_offset exceeds reply length")
	}
	end := min(offset+limit, len(chars))
	page := textPage{text: string(chars[offset:end]), complete: end == len(chars), total: len(chars)}
	if !page.complete {
		page.next = end
	}
	return page, nil
}

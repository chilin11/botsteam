package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const taskReplyPageDefault = 6000
const taskReplyPageMax = 8000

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
		reply, err := e.store.GetTaskFinalReply(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		if reply == nil {
			result["reply_unavailable_reason"] = "no_saved_final_reply"
		} else {
			chars := []rune(reply.Text)
			if req.ReplyOffset > len(chars) {
				return nil, errors.New("reply_offset exceeds reply length")
			}
			end := min(req.ReplyOffset+req.ReplyLimit, len(chars))
			complete, next := end == len(chars), 0
			if !complete {
				next = end
			}
			result["reply_available"], result["reply_source"] = true, "terminal_event"
			result["reply"], result["reply_offset"] = string(chars[req.ReplyOffset:end]), req.ReplyOffset
			result["reply_complete"], result["reply_truncated"], result["next_reply_offset"] = complete, !complete, next
			result["reply_total_chars"], result["reply_total_bytes"] = len(chars), len(reply.Text)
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

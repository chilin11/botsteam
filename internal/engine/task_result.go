package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/store"
	"botsteam/internal/verification"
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
		DependencyOnly       bool   `json:"dependency_only,omitempty"`
	}
	if err := decodeArgs(args, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.TaskID) == "" {
		return nil, errors.New("task_id required")
	}
	if req.ReplyOffset < 0 || req.ReplyLimit < 0 || req.ReplyLimit > taskReplyPageMax {
		return nil, errors.New("invalid reply_offset or reply_limit (maximum 8000 characters)")
	}
	if req.QuestionAfterEventID < 0 {
		return nil, errors.New("invalid question_after_event_id")
	}
	if req.ReplyLimit == 0 {
		req.ReplyLimit = taskReplyPageDefault
	}
	target, err := e.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, errors.New("task not found; use an exact task_id from this conversation, not a plan key or run ID")
	}
	if target.ProjectID != caller.ProjectID {
		return nil, errors.New("cannot inspect task from another project")
	}
	_, runtimeCall := ctx.Value(runtimeRunKey{}).(string)
	leader := caller.ParentID == "" && caller.Mode == core.ModeLeader && !caller.ReadOnly && caller.Kind == "" && caller.Loop == nil
	// Both Pi and ACP bind runtime calls. Members cannot opt into the leader view,
	// even by explicitly passing reply_only=false. Internal readers retain legacy summaries.
	if req.DependencyOnly || caller.ParentID != "" || !leader && (runtimeCall || req.ReplyOnly) {
		return e.dependencyReplyPage(ctx, caller, target, req.ReplyOffset, req.ReplyLimit, runtimeCall || req.DependencyOnly || req.ReplyOnly)
	}
	if runtimeCall && req.ReplyOffset > 0 && req.QuestionAfterEventID == 0 {
		req.ReplyOnly = true
	}
	sameChat := sameReplyConversation(caller, target)
	if req.ReplyOnly && !sameChat {
		return nil, errors.New("reply_only requires the same conversation")
	}
	if runtimeCall || req.ReplyOnly {
		project, err := e.store.GetProject(ctx, caller.ProjectID)
		if err != nil {
			return nil, err
		}
		if project == nil || caller.AssignedEmployeeID == "" || caller.AssignedEmployeeID != project.LeaderEmployeeID {
			return nil, errors.New("reply_only requires the project coordinator")
		}
	}
	details := !req.ReplyOnly && req.ReplyOffset == 0
	result := map[string]any{
		"task_id": target.ID, "status": target.Status,
		"reply_available": false, "reply_complete": false, "reply_source": "unavailable",
		"trust": "model_reported_unverified",
	}
	switch {
	case !sameChat:
		result["reply_unavailable_reason"] = "outside_conversation"
	case !store.Terminal(target.Status):
		result["reply_unavailable_reason"] = "not_terminal"
	default:
		reply, err := e.store.GetTaskFinalReply(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		if reply == nil || reply.Text == "" {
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
				result["partial_output_available"], result["partial_output_source"] = true, source
				result["partial_output_run_id"], result["partial_output_clipped"] = partial.RunID, partial.Truncated
				if _, err := addReplyPage(result, "partial_output", partial.Text, req.ReplyOffset, req.ReplyLimit); err != nil {
					return nil, err
				}
			}
		} else {
			result["reply_available"], result["reply_source"] = true, "terminal_event"
			result["reply_total_bytes"] = len(reply.Text)
			result["reply_event_id"], result["reply_run_id"] = reply.EventID, reply.RunID
			result["reply_truncated"] = false
			page, err := addReplyPage(result, "reply", reply.Text, req.ReplyOffset, req.ReplyLimit)
			if err != nil {
				return nil, err
			}
			result["reply_truncated"] = !page.complete
		}
		// Command receipts are private to this chat/team, independent of whether
		// the model supplied a final reply (including failed/cancelled Runs).
		if details {
			events, write, clipped, err := e.store.RecentCommandEvents(ctx, target)
			if err != nil {
				return nil, err
			}
			result["command_evidence"] = commandEvidenceFrom(events, write, clipped)
			if target.Status == core.TaskCompleted {
				if ver, err := e.store.VerificationEvidence(ctx, target.ProjectID, []string{target.ID}, false); err == nil && len(ver) > 0 {
					result["verification_evidence"] = projectVerificationEvidence(ver)
				}
			}
		}
	}
	if !req.ReplyOnly {
		addResultSummary(result, target)
	}
	if details {
		result["handoff"], result["control"] = target.Handoff, target.Control
	}
	// User choices and full original briefs retain their actual-parent fence.
	if sameChat && target.ParentID == caller.ID && !req.ReplyOnly && (details || req.QuestionAfterEventID > 0) {
		page, err := e.questionDecisions(ctx, target.ID, req.QuestionAfterEventID)
		if err != nil {
			return nil, err
		}
		result["user_decisions"], result["next_question_event_id"] = page.Decisions, page.Next
		result["question_decisions_complete"] = page.Next == 0
		if details {
			result["title"], result["description"] = target.Title, target.Description
			result["dependency_task_ids"], result["input_handoff"] = target.DependencyTaskIDs, target.InputHandoff
		}
	}
	return result, nil
}

func addResultSummary(result map[string]any, target *core.Task) {
	result["result_summary"] = target.ResultSummary
	result["result_summary_truncated"] = strings.HasSuffix(target.ResultSummary, "\n[bounded]")
}

// dependencyReplyPage is an optional lookup; task briefs already carry full replies.
func (e *Engine) dependencyReplyPage(ctx context.Context, caller, target *core.Task, offset, limit int, compact bool) (map[string]any, error) {
	sibling := caller.ParentID != "" && target.ParentID == caller.ParentID && sameReplyConversation(caller, target)
	if !sibling || !slices.Contains(caller.DependencyTaskIDs, target.ID) || target.Status != core.TaskCompleted {
		// Internal receipt lookups are independent of delivery access; never expose them to member Runs.
		if sibling && !compact && offset == 0 && store.Terminal(target.Status) {
			events, write, clipped, err := e.store.RecentCommandEvents(ctx, target)
			if err != nil {
				return nil, err
			}
			if len(events) > 0 {
				return map[string]any{"reply_available": false, "reply_unavailable_reason": "not_completed_dependency", "command_evidence": commandEvidenceFrom(events, write, clipped)}, nil
			}
		}
		return nil, errors.New("only a declared and completed upstream delivery can be read here")
	}
	reply, err := e.store.GetTaskFinalReply(ctx, target.ID)
	if err != nil {
		return nil, err
	}
	if reply == nil || reply.Text == "" {
		return map[string]any{"task_id": target.ID, "reply_available": false, "reply_complete": false, "reply_unavailable_reason": "no_saved_final_reply"}, nil
	}
	result := map[string]any{"task_id": target.ID, "reply_available": true, "reply_source": "terminal_event", "reply_event_id": reply.EventID}
	page, err := addReplyPage(result, "reply", reply.Text, offset, limit)
	if err != nil {
		return nil, err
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
	if !compact {
		addResultSummary(result, target)
		if ver, err := e.store.VerificationEvidence(ctx, target.ProjectID, []string{target.ID}, false); err == nil && len(ver) > 0 {
			result["verification_evidence"] = projectVerificationEvidence(ver)
		}
	}
	return result, nil
}

type verificationReceiptView struct {
	ID                 string `json:"id"`
	RunID              string `json:"run_id"`
	HandoffRevision    int    `json:"handoff_revision"`
	WorkspaceIdentity  string `json:"workspace_identity"`
	CommandDigest      string `json:"command_digest"`
	ExitCode           *int   `json:"exit_code,omitempty"`
	CleanupConfirmed   bool   `json:"cleanup_confirmed"`
	Outcome            string `json:"outcome"`
	VerdictSource      string `json:"verdict_source"`
	Reusable           bool   `json:"reusable"`
	InvalidationReason string `json:"invalidation_reason,omitempty"`
}

func projectVerificationEvidence(items []verification.Evidence) []verificationReceiptView {
	out := make([]verificationReceiptView, 0, min(len(items), 16))
	for _, it := range items[:min(len(items), 16)] {
		out = append(out, verificationReceiptView{
			ID:                 it.ID,
			RunID:              it.RunID,
			HandoffRevision:    it.HandoffRevision,
			WorkspaceIdentity:  it.WorkspaceIdentity,
			CommandDigest:      it.CommandDigest,
			ExitCode:           it.ExitCode,
			CleanupConfirmed:   it.CleanupConfirmed,
			Outcome:            it.Outcome,
			VerdictSource:      it.VerdictSource,
			Reusable:           it.Reusable,
			InvalidationReason: it.InvalidationReason,
		})
	}
	return out
}

type textPage struct {
	text        string
	complete    bool
	next, total int
}

// Reserve the compact JSON envelope, including the widest possible cursor, before
// adding escaped text. Only legacy full views add metadata after this point.
func addReplyPage(result map[string]any, field, text string, offset, limit int) (textPage, error) {
	total := utf8.RuneCountInString(text)
	if offset > total {
		return textPage{}, errors.New("reply_offset exceeds reply length; start at 0 and only use next_reply_offset from the preceding page")
	}
	end := min(offset+limit, total)
	// A saved answer can be several MiB; decode only this page into a rune slice.
	startByte, endByte := len(text), len(text)
	index := 0
	for pos := range text {
		if index == offset {
			startByte = pos
		}
		if index == end {
			endByte = pos
			break
		}
		index++
	}
	page := textPage{text: text[startByte:endByte], complete: end == total, total: total}
	if !page.complete {
		page.next = end
	}
	// Count escaped JSON bytes too: ACP's native wrapper can clip large tool output.
	result[field], result[field+"_offset"], result[field+"_total_chars"] = "", offset, page.total
	result[field+"_complete"], result["next_reply_offset"] = false, page.total
	envelope, err := json.Marshal(result)
	if err != nil {
		return textPage{}, err
	}
	pageTextBudget := (6 << 10) - len(envelope) + 2
	if pageTextBudget < 8 {
		return textPage{}, errors.New("reply metadata exceeds transport budget")
	}
	if raw, _ := json.Marshal(page.text); len(raw) > pageTextBudget {
		chars := []rune(page.text)
		count := sort.Search(len(chars)+1, func(n int) bool {
			chunk, _ := json.Marshal(string(chars[:n]))
			return len(chunk) > pageTextBudget
		}) - 1
		page.text, page.complete, page.next = string(chars[:count]), false, offset+count
	}
	result[field], result[field+"_complete"], result["next_reply_offset"] = page.text, page.complete, page.next
	return page, nil
}

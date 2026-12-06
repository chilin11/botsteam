package engine

import (
	"encoding/json"
	"errors"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

var errLeaderTakeoverRequired = errors.New("a member failed: finish the remaining scope directly; do not redelegate it or change the member's model")

// A stopped scope is never a fallback opportunity. Explicit capability escalation
// keeps its existing single-continuation contract; execution/model failures do not
// become capability escalations just because a member could not run.
func takeoverStopped(control *core.TaskControl) bool {
	return control != nil && (control.UserInterrupted || control.DispatchPaused || control.BlockedBy != "" || control.ReplacementID != "")
}

func leaderTakeoverCandidates(rows []core.Task, control *core.TaskControl) []core.Task {
	if takeoverStopped(control) {
		return nil
	}
	blocked := map[string]bool{}
	for _, child := range rows {
		if takeoverStopped(child.Control) || child.Status == core.TaskCancelled || child.Status == core.TaskInterrupted || needsCapabilityEscalation(&child, child.ResultSummary) {
			blocked[child.ID] = true
		}
	}
	// Respect transitive stop/escalation boundaries even in legacy rows whose
	// dependency failure was recorded before a blocked_by control was available.
	for changed := true; changed; {
		changed = false
		for _, child := range rows {
			if blocked[child.ID] {
				continue
			}
			for _, dep := range child.DependencyTaskIDs {
				if blocked[dep] {
					blocked[child.ID], changed = true, true
					break
				}
			}
		}
	}
	var out []core.Task
	for _, child := range rows {
		if child.Status == core.TaskFailed && !blocked[child.ID] {
			out = append(out, child)
		}
	}
	return out
}

type leaderTakeover struct {
	TaskID        string             `json:"task_id"`
	EmployeeID    string             `json:"failed_employee_id"`
	Title         string             `json:"title"`
	Kind          string             `json:"kind,omitempty"`
	ReadOnly      bool               `json:"read_only,omitempty"`
	Brief         string             `json:"brief_including_acceptance"`
	Dependencies  []string           `json:"dependency_task_ids,omitempty"`
	Truncated     bool               `json:"truncated,omitempty"`
	UserDecisions []questionDecision `json:"user_decisions,omitempty"`
	// Characters the failed Run already streamed; read them with task_result
	// (partial_output) before redoing: the work may be complete already.
	PartialOutputChars int `json:"partial_output_chars,omitempty"`
}

// Transfer bounded persisted work, never a member's chat. Full briefs, upstream
// handoffs and outcomes remain available through task_result when omitted/clipped.
func leaderTakeoverPacket(rows []core.Task, control *core.TaskControl, decisions map[string]questionDecisionPage, partial map[string]int) ([]leaderTakeover, []string) {
	var out []leaderTakeover
	var omitted []string
	used := 2
	for _, child := range leaderTakeoverCandidates(rows, control) {
		work := leaderTakeover{TaskID: child.ID, EmployeeID: child.AssignedEmployeeID, Title: store.BoundText(child.Title, 512), Kind: child.Kind, ReadOnly: child.ReadOnly, Brief: store.BoundText(child.Description, 2400), Dependencies: child.DependencyTaskIDs}
		work.PartialOutputChars = partial[child.ID]
		if decisions != nil {
			page := decisions[child.ID]
			if page.Next != 0 {
				omitted = append(omitted, child.ID)
				continue
			}
			work.UserDecisions = page.Decisions
		}
		work.Truncated = work.Title != child.Title || work.Brief != child.Description
		raw, _ := json.Marshal(work)
		for len(raw) > 4096 && len(work.Brief) > 0 {
			work.Brief, work.Truncated = store.BoundText(work.Brief, len(work.Brief)/2), true
			raw, _ = json.Marshal(work)
		}
		if len(raw) > 4096 || used+len(raw)+1 > 16*1024 {
			omitted = append(omitted, child.ID)
			continue
		}
		used += len(raw) + 1
		out = append(out, work)
	}
	return out, omitted
}

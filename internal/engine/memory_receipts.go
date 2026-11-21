package engine

import (
	"context"
	"encoding/json"
	"time"

	"botsteam/internal/core"
)

// A successful Pi tool-result receipt, not an HTTP search or model adoption.
func (e *Engine) observeMemoryReceipt(taskID, runID, kind string, raw json.RawMessage) {
	if kind == "auto_compaction_end" {
		var receipt struct {
			Result       json.RawMessage `json:"result"`
			Aborted      bool            `json:"aborted"`
			ErrorMessage string          `json:"errorMessage"`
		}
		if json.Unmarshal(raw, &receipt) == nil && !receipt.Aborted && receipt.ErrorMessage == "" && len(receipt.Result) > 0 && string(receipt.Result) != "null" {
			e.markMemoryRefresh(taskID, runID)
		}
		return
	}
	if kind != "tool_execution_end" {
		return
	}
	var receipt struct {
		ToolName string `json:"toolName"`
		IsError  bool   `json:"isError"`
		Result   struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &receipt) != nil || receipt.ToolName != "memory_search" || receipt.IsError || receipt.Result.IsError {
		return
	}
	type item struct {
		core.InputReference
		Representation string `json:"representation"`
		Done           bool   `json:"done"`
	}
	refs := []item{}
	for _, c := range receipt.Result.Content {
		if c.Type != "text" || len(c.Text) > knowledgeBudget {
			continue
		}
		var rows []item
		if json.Unmarshal([]byte(c.Text), &rows) != nil {
			continue
		}
		for _, row := range rows {
			if row.ID != "" && len(row.ID) <= 128 && row.Revision > 0 && len(refs) < 5 {
				row.Kind = "memory"
				refs = append(refs, row)
			}
		}
	}
	if len(refs) == 0 {
		return
	}
	e.mu.Lock()
	j := e.jobs[taskID]
	if j == nil || j.runID != runID || j.memory == nil {
		e.mu.Unlock()
		return
	}
	delivered := []core.InputReference{}
	for _, ref := range refs {
		addMemoryPin(&j.memory.checkpoint, ref.ID, ref.Revision)
		if _, exists := j.memory.receipts[ref.ID]; exists || len(j.memory.receipts) < memoryCheckpointLimit {
			j.memory.receipts[ref.ID] = ref.Revision
		} else {
			j.memory.receiptsOverflow = true
		}
		switch ref.Representation {
		case "deferred": // pin exposure, but do not count a card as a delivered body
			continue
		case "parts":
			if !ref.Done || j.memory.completedPages[ref.InputReference] || len(j.memory.completedPages) >= memoryCheckpointLimit {
				continue
			}
			if j.memory.completedPages == nil {
				j.memory.completedPages = map[core.InputReference]bool{}
			}
			j.memory.completedPages[ref.InputReference] = true
		}
		delivered = append(delivered, ref.InputReference)
	}
	e.mu.Unlock()
	e.recordMemoryDelivery(taskID, runID, delivered)
}
func (e *Engine) recordMemoryDelivery(taskID, runID string, refs []core.InputReference) {
	if len(refs) == 0 {
		return
	}
	ctx, cancel := e.cleanupContext()
	defer cancel()
	payload, _ := json.Marshal(refs)
	_ = e.emit(ctx, taskID, runID, "memory_recalled", string(payload))
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}
	_ = e.store.RecordMemoryAccess(ctx, ids, time.Now().UTC())
}

// Persist after the reliable event stream drains, including accepted prompts
// cancelled later. This cursor records delivery only; task delivery cursors keep
// their stricter settled-turn contract.
func (e *Engine) checkpointMemory(ctx context.Context, j *job, plan sessionPlan, marker *sessionMarker) {
	cp, _ := e.memorySnapshot(j)
	marker.Memory = &cp
	if err := plan.writeMarker(*marker); err != nil {
		_ = e.emit(ctx, j.taskID, j.runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
	}
}

func (e *Engine) persistMemoryAttempt(ctx context.Context, j *job, plan sessionPlan, next *sessionMarker, accepted bool) {
	if accepted {
		e.checkpointMemory(ctx, j, plan, next)
		return
	}
	if plan.kind == sessionFresh {
		return
	} // orphan history is never resumed
	// A lost ACK may have started Pi, but is not proof of delivery.
	old := plan.marker
	cp, _ := e.memorySnapshot(j)
	cp.Refresh, cp.Overflow = true, true
	old.Memory = &cp
	if err := plan.writeMarker(old); err != nil {
		_ = e.emit(ctx, j.taskID, j.runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
	}
}

func (e *Engine) stageMemoryPrompt(ctx context.Context, j *job, plan sessionPlan, marker sessionMarker, packet memoryBoundary) memoryBoundary {
	cp, _ := e.memorySnapshot(j)
	cp.Refresh, cp.Overflow = true, true
	marker.Memory = &cp
	if err := plan.writeMarker(marker); err != nil {
		// Optional recall never makes ordinary work depend on writable markers.
		packet.Recheck, packet.References = true, nil
		packet.next.Pins = map[string]int{}
		_ = e.emit(ctx, j.taskID, j.runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
	}
	return packet
}

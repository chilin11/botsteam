package engine

import (
	"context"
	"encoding/json"
	"time"

	"botsteam/internal/core"
)

// runCompactionReceipts is scoped to one reliable Run pump. Pi serializes its
// automatic compactions. Its documented wire format has no compaction ID, so a
// start/end pair occupies a Run-local slot; runtimes with an explicit ID can
// also correlate retransmissions. A retained-entry ID is not a compaction ID.
type runCompactionReceipts struct {
	engine        *Engine
	taskID, runID string
	emp           *core.Employee
	current       *compactionAttempt
	currentKey    string
	keyed         map[string]*compactionAttempt
}

func (e *Engine) newRunCompactionReceipts(taskID, runID string, emp *core.Employee) *runCompactionReceipts {
	return &runCompactionReceipts{engine: e, taskID: taskID, runID: runID, emp: emp}
}

// observe is called after flushing text/thinking. Only a newly persisted
// completion requests a real usage refresh; estimates never replace the ring.
func (r *runCompactionReceipts) observe(kind string, raw []byte) (completed bool, err error) {
	start, handled := compactionEvent(kind)
	if !handled {
		return false, nil
	}
	var frame compactionFrame
	if json.Unmarshal(raw, &frame) != nil || frame.Reason == "manual" {
		return false, nil // the explicit RPC owns manual (including threshold/idle) receipts
	}
	trigger := frame.Reason
	if trigger != "overflow" {
		trigger = "threshold"
	}
	key := frame.CompactionID
	if key == "" {
		key = frame.LegacyID
	}
	if len(key) > 128 {
		key = ""
	}
	if existing := r.keyed[key]; existing != nil {
		if start {
			return false, nil
		}
		return r.finish(existing, frame.terminalReceipt())
	}
	if start {
		if r.current != nil && !r.current.terminal {
			if r.currentKey == key || r.currentKey == "" || key == "" {
				if r.currentKey == "" && key != "" {
					r.remember(key, r.current)
					r.currentKey = key
				}
				return false, nil
			}
			if err := r.settle(); err != nil {
				return false, err
			}
		}
		a := newCompactionAttempt(r.taskID, r.runID, trigger, r.emp)
		ctx, cancel := r.engine.cleanupContext()
		defer cancel()
		if err := a.start(ctx, r.engine); err != nil {
			return false, err
		}
		r.current, r.currentKey = a, key
		r.remember(key, a)
		return false, nil
	}
	a := r.current
	if a == nil || key != "" && r.currentKey != "" && r.currentKey != key || key != "" && a.terminal {
		// End-only legacy frames are valid. If neither a start nor an ID
		// exists, identical bodies cannot establish that two attempts are one.
		a = newCompactionAttempt(r.taskID, r.runID, trigger, r.emp)
	} else if key != "" {
		r.currentKey = key
	}
	r.remember(key, a)
	return r.finish(a, frame.terminalReceipt())
}

func (r *runCompactionReceipts) remember(key string, a *compactionAttempt) {
	if key == "" {
		return
	}
	if r.keyed == nil {
		r.keyed = make(map[string]*compactionAttempt)
	}
	r.keyed[key] = a
}

func (r *runCompactionReceipts) finish(a *compactionAttempt, end compactionTerminal) (bool, error) {
	ctx, cancel := r.engine.cleanupContext()
	defer cancel()
	persisted, err := a.finish(ctx, r.engine, end, "")
	if persisted && end.state == "completed" {
		r.engine.markMemoryRefresh(r.taskID, r.runID)
		r.engine.cacheWindows.forget(r.runID)
		return true, nil
	}
	return false, err
}

func (r *runCompactionReceipts) settle() error {
	if r.current == nil || r.current.terminal {
		return nil
	}
	_, err := r.finish(r.current, compactionTerminal{state: "aborted", errorCode: "terminal_receipt_missing"})
	return err
}

// A successful Pi tool-result receipt, not an HTTP search or model adoption.
func (e *Engine) observeMemoryReceipt(taskID, runID, kind string, raw json.RawMessage) (header toolEventHeader) {
	if start, handled := compactionEvent(kind); handled {
		// Transitional fallback until the shared Run pump routes compaction
		// frames to its runCompactionReceipts instance before this hook.
		var frame compactionFrame
		if !start && json.Unmarshal(raw, &frame) == nil && frame.Reason != "manual" && frame.terminalReceipt().state == "completed" {
			e.markMemoryRefresh(taskID, runID)
		}
		return
	}
	if kind != "tool_execution_end" {
		return
	}
	header = readToolEventHeader(raw)
	// A malformed call ID invalidates command tracking, not an otherwise valid
	// memory receipt. Keep the legacy decoder as fallback for malformed headers.
	if !header.invalid && header.ToolName != "memory_search" {
		return
	}
	if e.acpRun(taskID, runID) {
		return // ACP receipts come from the Go-side tool result (observeACPMemoryResult)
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
	texts := []string{}
	for _, c := range receipt.Result.Content {
		if c.Type == "text" {
			texts = append(texts, c.Text)
		}
	}
	e.pinMemoryReceipt(taskID, runID, texts)
	return
}

// observeACPMemoryResult records an ACP Run's successful memory_search from
// the exact result Go returned to its BotsTeam MCP tool, not from agy's echo
// (which may be reformatted or truncated). Pi Runs use their tool receipts.
func (e *Engine) observeACPMemoryResult(ctx context.Context, taskID string, result any) {
	runID, _ := ctx.Value(runtimeRunKey{}).(string)
	if runID == "" || !e.acpRun(taskID, runID) {
		return
	}
	if text, err := json.Marshal(result); err == nil {
		e.pinMemoryReceipt(taskID, runID, []string{string(text)})
	}
}

func (e *Engine) acpRun(taskID, runID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.jobs[taskID]
	return j != nil && j.runID == runID && core.IsACPProvider(j.runProvider)
}

// Receipt payloads never carry text, query terms or pagination state.
type MemoryRecallExposure struct {
	core.InputReference
	Representation string `json:"representation"`
}

// pinMemoryReceipt pins the memory rows a successful memory_search delivered.
func (e *Engine) pinMemoryReceipt(taskID, runID string, texts []string) {
	type item struct {
		core.InputReference
		Representation string `json:"representation"`
		Done           bool   `json:"done"`
	}
	refs := []item{}
	for _, text := range texts {
		if len(text) > knowledgeBudget {
			continue
		}
		var rows []item
		if json.Unmarshal([]byte(text), &rows) != nil {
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
	delivered := []MemoryRecallExposure{}
	for _, ref := range refs {
		addMemoryPin(&j.memory.checkpoint, ref.ID, ref.Revision)
		if _, exists := j.memory.receipts[ref.ID]; exists || len(j.memory.receipts) < memoryCheckpointLimit {
			j.memory.receipts[ref.ID] = ref.Revision
		} else {
			j.memory.receiptsOverflow = true
		}
		switch ref.Representation {
		case "snippet", "card":
			delivered = append(delivered, MemoryRecallExposure{ref.InputReference, ref.Representation})
			continue
		case "deferred", refOnly:
			continue
		case "parts":
			if !ref.Done || j.memory.completedPages[ref.InputReference] || len(j.memory.completedPages) >= memoryCheckpointLimit {
				continue
			}
			if j.memory.completedPages == nil {
				j.memory.completedPages = map[core.InputReference]bool{}
			}
			j.memory.completedPages[ref.InputReference] = true
		case "", "full": // legacy full search results
		default:
			continue
		}
		delivered = append(delivered, MemoryRecallExposure{ref.InputReference, "full"})
	}
	e.mu.Unlock()
	e.recordMemoryExposure(taskID, runID, delivered)
}
func (e *Engine) recordMemoryDelivery(taskID, runID string, refs []core.InputReference) {
	rows := make([]MemoryRecallExposure, 0, len(refs))
	for _, ref := range refs {
		rows = append(rows, MemoryRecallExposure{ref, "full"})
	}
	e.recordMemoryExposure(taskID, runID, rows)
}
func (e *Engine) recordMemoryExposure(taskID, runID string, refs []MemoryRecallExposure) {
	if len(refs) == 0 {
		return
	}
	ctx, cancel := e.cleanupContext()
	defer cancel()
	payload, _ := json.Marshal(refs)
	_ = e.emit(ctx, taskID, runID, "memory_recalled", string(payload))
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Representation == "full" {
			ids = append(ids, ref.ID)
		}
	}
	if len(ids) > 0 {
		_ = e.store.RecordMemoryAccess(ctx, ids, time.Now().UTC())
	}
}

// Persist after the reliable event stream drains, including accepted prompts
// cancelled later. This cursor records delivery only; task delivery cursors keep
// their stricter settled-turn contract.
func (e *Engine) checkpointMemory(ctx context.Context, j *job, plan sessionPlan, marker *sessionMarker) {
	cp, _ := e.memorySnapshot(j)
	marker.Memory = &cp
	if err := plan.writeMarker(*marker); err != nil {
		e.markMemoryRefresh(j.taskID, j.runID)
		marker.Memory.Refresh = true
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
		packet = memoryBoundary{Note: memoryBoundaryNote, Recheck: true, checkpointFailed: true, compactions: packet.compactions,
			next: memoryCheckpoint{Initialized: true, Refresh: true, Overflow: true, Pins: map[string]int{}}}
		_ = e.emit(ctx, j.taskID, j.runID, "session_warning", `{"code":"session_checkpoint_unavailable"}`)
	}
	return packet
}

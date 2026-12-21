package engine

import (
	"encoding/json"
	"slices"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const coreVersion = 1
const refOnly = "ref_only"

type CoreExposure = core.MemoryExposure

// A separate prompt wire type keeps reference-only rows on an allowlist, even
// if additional fields are added to manual search or paging in the future.
type memoryPromptRows []recalledMemory

func (rows memoryPromptRows) MarshalJSON() ([]byte, error) {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		if row.Representation == refOnly {
			out = append(out, struct {
				ID             string `json:"id"`
				Revision       int    `json:"revision"`
				Representation string `json:"representation"`
				ReadRequired   bool   `json:"read_required"`
			}{row.ID, row.Revision, refOnly, true})
		} else {
			out = append(out, row)
		}
	}
	return json.Marshal(out)
}
func compactReference(m core.MemoryEntry) recalledMemory {
	return recalledMemory{ID: m.ID, Revision: m.Revision, Representation: refOnly, ReadRequired: true}
}
func (row recalledMemory) exposure() CoreExposure {
	return CoreExposure{ID: row.ID, Revision: row.Revision, Representation: row.Representation}
}
func (rows memoryPromptRows) exposures() []CoreExposure {
	out := make([]CoreExposure, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.exposure())
	}
	return out
}
func (rows memoryPromptRows) packedBytes() int {
	if len(rows) == 0 {
		return 0
	}
	b, _ := json.Marshal(rows)
	return len(b)
}

// Reserve a compact reference for every later slot that can fit. A legacy
// oversized ID cannot block all later rows. A retry sends only missing slots.
func attachCoreMemories(t *core.Task, cp memoryCheckpoint, packet *memoryBoundary, mems []core.MemoryEntry, freshness func(core.MemoryEntry) *memoryFreshness) {
	if len(mems) > store.MaxCoreMemories {
		for _, m := range mems[store.MaxCoreMemories:] {
			packet.overflow = append(packet.overflow, core.MemoryOverflow{ID: m.ID, Revision: m.Revision, Reason: "slot_limit"})
		}
		mems = mems[:store.MaxCoreMemories]
	}
	next := &packet.next
	next.CoreVersion, next.Core = coreVersion, coreFingerprint(mems)
	reuse := cp.Initialized && cp.CoreVersion == coreVersion && !cp.Refresh && !packet.Recheck && cp.Core == next.Core
	next.CoreProvided, next.CorePending = nil, nil
	var waiting []core.MemoryEntry
	for _, m := range mems {
		if reuse && cp.Pins[m.ID] == m.Revision {
			i := slices.IndexFunc(cp.CoreProvided, func(r CoreExposure) bool {
				return r.ID == m.ID && r.Revision == m.Revision && (r.Representation == "full" || r.Representation == "card" || r.Representation == refOnly)
			})
			if i >= 0 {
				next.CoreProvided = append(next.CoreProvided, cp.CoreProvided[i])
				continue
			}
		}
		waiting = append(waiting, m)
	}
	// The order of the reservation array is the final wire order. Only upgrade
	// a row if the entire serialized array still fits, including JSON escapes.
	var selected []core.MemoryEntry
	for _, m := range waiting {
		trial := append(packet.Core, compactReference(m))
		if trial.packedBytes() > memoryCoreBudget || len(m.ID) > 128 {
			next.CorePending = append(next.CorePending, memoryReference{m.ID, m.Revision})
			packet.overflow = append(packet.overflow, core.MemoryOverflow{ID: m.ID, Revision: m.Revision, Reason: "byte_budget"})
			continue
		}
		packet.Core = trial
		selected = append(selected, m)
	}
	for i, m := range selected {
		row, _ := memoryForRecall(m, t, nil)
		row.Freshness = freshness(m)
		row.Representation = "full"
		packet.Core[i] = row
		if packet.Core.packedBytes() > memoryCoreBudget {
			packet.Core[i] = memoryCardRow(row)
			if packet.Core.packedBytes() > memoryCoreBudget {
				packet.Core[i] = compactReference(m)
			}
		}
		next.CoreProvided = append(next.CoreProvided, packet.Core[i].exposure())
		addMemoryPin(next, m.ID, m.Revision)
	}
}

func (e *Engine) recordAcceptedBoundary(taskID, runID string, round int, p memoryBoundary) {
	if p.checkpointFailed {
		return
	}
	receipt := core.MemoryBoundaryReceipt{Round: round, PackedBytes: p.Core.packedBytes(), Core: p.Core.exposures(), References: p.References.exposures(), Overflow: append([]core.MemoryOverflow{}, p.overflow...)}
	raw, _ := json.Marshal(struct {
		core.MemoryBoundaryReceipt
		store.EmployeeBoundaryReceipt
	}{receipt, p.employeeReceipt})
	ctx, cancel := e.cleanupContext()
	defer cancel()
	if err := e.emit(ctx, taskID, runID, "memory_boundary", string(raw)); err != nil {
		_ = e.emit(ctx, taskID, runID, "session_warning", `{"code":"memory_boundary_unavailable"}`)
	}
	e.recordMemoryDelivery(taskID, runID, p.inputReferences())
}

package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const (
	// memoryCoreBudget bounds the always-provided project_core block (JSON bytes).
	memoryCoreBudget = core.MemoryCoreBudget
	// Automatic recall: a few full references, then short cards the model can open.
	memoryStartupFull        = 2
	memoryStartupCards       = 2
	memoryCardRepresentation = "card"
)

func coreFingerprint(mems []core.MemoryEntry) string {
	if len(mems) == 0 {
		return ""
	}
	h := sha256.New()
	for _, m := range mems {
		fmt.Fprintf(h, "%s:%d\n", m.ID, m.Revision)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// attachStartupMemories offers this turn's relevant memories: up to two full
// references, then summary cards, including strong hits from the Bot's other
// projects or environments (marked by applicability, never as full text).
func (e *Engine) attachStartupMemories(ctx context.Context, t *core.Task, p *core.Project, cp memoryCheckpoint, packet *memoryBoundary, coreMems []core.MemoryEntry, freshness func(core.MemoryEntry) *memoryFreshness) error {
	env, query := memoryEnvironment(p), specificMemoryGoal(t)
	if env == "" || env == "no-workspace" || query == "" {
		return nil
	}
	pins := cp.Pins
	if cp.Refresh {
		pins = nil
	}
	mems, err := e.store.SearchStartupMemories(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, env, query, pins)
	if err != nil {
		return err
	}
	skip := map[string]bool{}
	for id := range packet.employeeSkip {
		skip[id] = true
	}
	for _, m := range coreMems {
		skip[m.ID] = true
	}
	mems = slices.DeleteFunc(mems, func(m core.MemoryEntry) bool { return skip[m.ID] || m.PinTier != core.MemoryPinNone })
	budget := memoryStartupBudget + packet.Core.packedBytes() + packet.EmployeeCore.packedBytes()
	full, cards := 0, 0
	offer := func(row recalledMemory, allowFull bool) {
		if allowFull {
			row.Representation = "full"
		}
		if allowFull && full < memoryStartupFull && packet.fits(row, budget) {
			packet.References = append(packet.References, row)
			addMemoryPin(&packet.next, row.ID, row.Revision)
			full++
			return
		}
		if card := memoryCardRow(row); cards < memoryStartupCards && packet.fits(card, budget) {
			packet.References = append(packet.References, card)
			addMemoryPin(&packet.next, card.ID, card.Revision)
			cards++
		}
	}
	for _, item := range freshFirst(mems, freshness) {
		row, ok := memoryForRecall(item.memory, t, nil)
		if !ok {
			continue
		}
		skip[row.ID] = true
		row.Applicability = memoryApplicability(row.SourceEnvironment, env)
		row.Freshness = item.freshness
		offer(row, true)
		if full >= memoryStartupFull && cards >= memoryStartupCards {
			return nil
		}
	}
	if cards >= memoryStartupCards {
		return nil
	}
	return e.offerCrossMemories(ctx, t, env, query, pins, skip, packet.employeePolicy, func(row recalledMemory) bool {
		offer(row, false)
		return cards < memoryStartupCards
	})
}

// offerCrossMemories finds the Bot's strongly matching memories that the
// same-project, same-environment startup search excludes by design.
func (e *Engine) offerCrossMemories(ctx context.Context, t *core.Task, env, query string, pins map[string]int, skip map[string]bool, snapshot store.MemoryPolicy, offer func(recalledMemory) bool) error {
	evidence := store.CrossMemoryEvidence(query)
	if evidence == nil {
		return nil
	}
	mems, err := e.store.SearchTaskMemories(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, query, 20)
	if err != nil {
		return err
	}
	policy, _ := e.store.ProjectMemoryPolicy(ctx, t.ProjectID) // errors fail closed to off
	names := map[string]string{}
	for _, m := range mems {
		if m.PinTier != core.MemoryPinNone || skip[m.ID] || pins[m.ID] == m.Revision || m.ProjectID == t.ProjectID && m.SourceEnvironment == env || !evidence(m) {
			continue
		}
		if m.ProjectID != "" && m.ProjectID != t.ProjectID {
			if snapshot != policy {
				continue
			}
			switch policy.CrossProject {
			case store.MemorySummary: // explicit opt-in
			case store.MemoryRefOnly:
				skip[m.ID] = true
				if !offer(compactReference(m)) {
					return nil
				}
				continue
			default:
				continue
			}
		}
		if _, seen := names[m.ProjectID]; !seen && m.ProjectID != "" && m.ProjectID != t.ProjectID {
			names[m.ProjectID] = e.memoryProjectName(ctx, m.ProjectID)
		}
		row, ok := memoryForRecall(m, t, names)
		if !ok {
			continue
		}
		skip[row.ID] = true
		row.Applicability = memoryApplicability(row.SourceEnvironment, env)
		if !offer(row) {
			return nil
		}
	}
	return nil
}

// memoryCardRow is a short summary: enough to judge relevance, not to rely on.
func memoryCardRow(row recalledMemory) recalledMemory {
	if row.Representation == refOnly {
		return row
	}
	summary, source := store.EffectiveMemorySummary(core.MemoryEntry{Content: row.Content, Summary: row.authoredSummary})
	return recalledMemory{ID: row.ID, Revision: row.Revision, Scope: row.Scope, ProjectID: row.ProjectID, LearnedIn: row.LearnedIn,
		Trust: row.Trust, Kind: row.Kind, Title: row.Title, Content: summary, SummarySource: source, Verification: row.Verification,
		Retrieval: row.Retrieval, Applicability: row.Applicability, Freshness: row.Freshness,
		Representation: memoryCardRepresentation, ReadRequired: true}
}

func (p *memoryBoundary) fits(row recalledMemory, budget int) bool {
	p.References = append(p.References, row)
	b, _ := json.Marshal(p)
	p.References = p.References[:len(p.References)-1]
	return len(knowledgeHeader)+len(b)+2 <= budget
}

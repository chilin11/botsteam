package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"botsteam/internal/core"
)

const (
	// memoryCoreBudget bounds the always-provided project_core block (JSON bytes).
	memoryCoreBudget = 2048
	// Automatic recall: a few full references, then short cards the model can open.
	memoryStartupFull        = 2
	memoryStartupCards       = 2
	memoryCardRepresentation = "card"
	memoryCardSummaryRunes   = 120
	// A cross-project or cross-environment hit is offered only on strong,
	// anchored evidence (title or aliases with several matched terms).
	memoryCrossMinTerms = 3
)

// attachCoreMemories adds the project's user-confirmed core facts (cf. Letta
// memory blocks). They are re-sent only when new to this session context: a
// fresh or rebuilt context, a recheck (e.g. after compaction), or a change.
func (e *Engine) attachCoreMemories(ctx context.Context, t *core.Task, cp memoryCheckpoint, packet *memoryBoundary) error {
	mems, err := e.store.CoreProjectMemories(ctx, t.ProjectID)
	if err != nil {
		return err
	}
	fingerprint := coreFingerprint(mems)
	packet.next.Core = fingerprint
	if fingerprint == "" || fingerprint == cp.Core && cp.Initialized && !cp.Refresh && !packet.Recheck {
		return nil
	}
	freshness := e.memoryFreshnessCheck(ctx, t.ProjectID)
	used := 2
	for _, m := range mems {
		row, ok := memoryForRecall(m, t, nil)
		if !ok {
			continue
		}
		row.Freshness = freshness(m)
		if b, _ := json.Marshal(row); used+len(b)+1 > memoryCoreBudget {
			row = memoryCardRow(row) // keep every core fact visible, at least as a card
		}
		b, _ := json.Marshal(row)
		if used+len(b)+1 > memoryCoreBudget {
			break
		}
		used += len(b) + 1
		packet.Core = append(packet.Core, row)
		addMemoryPin(&packet.next, row.ID, row.Revision)
	}
	return nil
}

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
func (e *Engine) attachStartupMemories(ctx context.Context, t *core.Task, p *core.Project, cp memoryCheckpoint, packet *memoryBoundary) error {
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
	for _, row := range packet.Core {
		skip[row.ID] = true
	}
	if coreMems, err := e.store.CoreProjectMemories(ctx, t.ProjectID); err == nil {
		for _, m := range coreMems { // core facts are provided by project_core, never twice
			skip[m.ID] = true
		}
	}
	budget := memoryStartupBudget
	if len(packet.Core) > 0 {
		b, _ := json.Marshal(packet.Core)
		budget += len(b)
	}
	full, cards := 0, 0
	offer := func(row recalledMemory, allowFull bool) {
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
	freshness := e.memoryFreshnessCheck(ctx, t.ProjectID)
	for _, item := range freshFirst(mems, freshness) {
		if skip[item.memory.ID] {
			continue
		}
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
	return e.offerCrossMemories(ctx, t, env, query, pins, skip, func(row recalledMemory) bool {
		offer(row, false)
		return cards < memoryStartupCards
	})
}

// offerCrossMemories finds the Bot's strongly matching memories that the
// same-project, same-environment startup search excludes by design.
func (e *Engine) offerCrossMemories(ctx context.Context, t *core.Task, env, query string, pins map[string]int, skip map[string]bool, offer func(recalledMemory) bool) error {
	mems, err := e.store.SearchTaskMemories(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, query, 20)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, m := range mems {
		if skip[m.ID] || pins[m.ID] == m.Revision || m.ProjectID == t.ProjectID && m.SourceEnvironment == env || !strongAnchoredMatch(m.Retrieval) {
			continue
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

func strongAnchoredMatch(match *core.MemoryMatch) bool {
	if match == nil || match.Method != "keyword" || len(match.MatchedTerms) < memoryCrossMinTerms {
		return false
	}
	return slices.Contains(match.Fields, "title") || slices.Contains(match.Fields, "aliases")
}

// memoryCardRow is a short summary: enough to judge relevance, not to rely on.
func memoryCardRow(row recalledMemory) recalledMemory {
	summary := []rune(row.Content)
	if len(summary) > memoryCardSummaryRunes {
		summary = append(summary[:memoryCardSummaryRunes], '…')
	}
	return recalledMemory{ID: row.ID, Revision: row.Revision, Scope: row.Scope, ProjectID: row.ProjectID, LearnedIn: row.LearnedIn,
		Trust: row.Trust, Kind: row.Kind, Title: row.Title, Content: string(summary), Verification: row.Verification,
		Retrieval: row.Retrieval, Applicability: row.Applicability, Freshness: row.Freshness,
		Representation: memoryCardRepresentation, ReadRequired: true}
}

func (p *memoryBoundary) fits(row recalledMemory, budget int) bool {
	p.References = append(p.References, row)
	b, _ := json.Marshal(p)
	p.References = p.References[:len(p.References)-1]
	return len(knowledgeHeader)+len(b)+2 <= budget
}

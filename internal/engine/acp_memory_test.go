package engine

import (
	"context"
	"encoding/json"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// agy shares Pi's memory cursor: its BotsTeam memory_search result (served by
// Go, not echoed by agy) pins delivered references; Pi keeps its tool receipts.
func TestACPMemorySearchPinsLikePi(t *testing.T) {
	e, db, parent, j := planFixture(t)
	ctx := context.Background()
	mem := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: parent.ProjectID, Title: "Deploy checklist", Content: "Run make release before tagging", Verification: core.VerificationValidated}
	if err := db.SaveMemory(ctx, mem); err != nil {
		t.Fatal(err)
	}
	search := func(provider string) memoryCheckpoint {
		t.Helper()
		e.mu.Lock()
		e.jobs[parent.ID] = j
		j.runID, j.runProvider, j.memory = "run-1", provider, &memoryState{receipts: map[string]int{}}
		e.mu.Unlock()
		if _, err := e.RuntimeTool(WithRuntimeRun(ctx, "run-1"), parent.ID, "memory_search", json.RawMessage(`{"query":"deploy checklist"}`)); err != nil {
			t.Fatal(err)
		}
		cp, _ := e.memorySnapshot(j)
		return cp
	}
	if cp := search(core.ACPProviderID); cp.Pins[mem.ID] != mem.Revision {
		t.Fatalf("ACP memory_search not pinned: %+v", cp)
	}
	if cp := search("openai"); len(cp.Pins) != 0 {
		t.Fatalf("Pi pinned from the HTTP result instead of its tool receipt: %+v", cp)
	}
	// A new native agy context starts the cursor over, with a recheck notice
	// when earlier turns (and their memory claims) may be recapped.
	e.mu.Lock()
	j.memory = &memoryState{checkpoint: memoryCheckpoint{Initialized: true, Pins: map[string]int{mem.ID: mem.Revision}}, receipts: map[string]int{mem.ID: mem.Revision}}
	e.mu.Unlock()
	e.resetMemoryContext(j)
	if cp, _ := e.memorySnapshot(j); !cp.Refresh || cp.Initialized || len(cp.Pins) != 0 || len(j.memory.receipts) != 0 {
		t.Fatalf("reset = %+v", cp)
	}
	resumed := &piruntime.EffectiveSettings{SessionID: "s1", ACPResumed: true}
	continued := sessionPlan{kind: sessionNewTurn, marker: sessionMarker{ACPSessionID: "s1"}}
	if !acpContextContinued(parent, continued, resumed) {
		t.Fatal("matching native session not treated as continued")
	}
	if acpContextContinued(parent, continued, &piruntime.EffectiveSettings{SessionID: "s2", ACPResumed: true}) || acpContextContinued(parent, sessionPlan{kind: sessionFresh}, resumed) || acpContextContinued(parent, continued, &piruntime.EffectiveSettings{SessionID: "s1"}) {
		t.Fatal("new native context treated as continued")
	}
}

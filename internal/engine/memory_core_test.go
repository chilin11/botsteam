package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestCoreExposureAcceptedOnlyAndBudget(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	j := &job{taskID: task.ID, runID: "accepted"}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	for i := range 8 {
		content := fmt.Sprintf("secret-sentinel-%d", i)
		if i != 1 {
			content += strings.Repeat("中\"<&\n", 350)
		}
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "private-title", Content: content, Kind: "core"})
	}
	packet, err := e.prepareMemoryBoundary(ctx, j, task, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(packet.Core)
	if len(raw) > 2048 || len(packet.Core) != 8 || len(packet.next.CoreProvided) != 8 || len(packet.next.Pins) != 8 || len(packet.next.CorePending) != 0 {
		t.Fatalf("%d %v", len(raw), packet.next)
	}
	if cp, _ := e.memorySnapshot(j); len(cp.CoreProvided) != 0 || len(cp.Pins) != 0 {
		t.Fatal("prepared is not accepted")
	}
	if status, err := s.ProjectCoreStatus(ctx, task.ProjectID, task.ID); err != nil || status.LastBoundary != nil {
		t.Fatal(status, err)
	}
	cp := e.acceptMemoryBoundary(j, packet)
	e.recordAcceptedBoundary(task.ID, j.runID, 1, packet)
	status, err := s.ProjectCoreStatus(ctx, task.ProjectID, task.ID)
	if err != nil || status.LastBoundary == nil || status.LastBoundary.PackedBytes != len(raw) || len(status.Items) != 8 {
		t.Fatal(status, err)
	}
	counts := map[string]int{}
	for i, item := range status.Items {
		counts[item.Delivery]++
		if item.Delivery != packet.Core[i].Representation || item.ProvidedRevision != item.Revision {
			t.Fatal(item)
		}
		m, err := s.GetMemory(ctx, item.ID)
		if err != nil || (m.AccessCount == 1) != (item.Delivery == "full") {
			t.Fatal(item, err)
		}
	}
	if counts["full"] == 0 || counts["card"] == 0 || counts[refOnly] == 0 || len(packet.inputReferences()) != counts["full"] {
		t.Fatal(counts)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if strings.Contains(event.Payload, "private-title") || strings.Contains(event.Payload, "secret-sentinel") {
			t.Fatal("event included private fields")
		}
	}
	again, err := e.prepareMemoryBoundary(ctx, j, task, nil, false)
	if err != nil || len(again.Core) != 0 {
		t.Fatal("repeated", err)
	}
	e.recordAcceptedBoundary(task.ID, j.runID, 2, again)
	status, err = s.ProjectCoreStatus(ctx, task.ProjectID, task.ID)
	if err != nil || status.LastBoundary.Round != 2 || status.Items[0].Delivery == "full" || status.Items[0].ProvidedRevision != 0 {
		t.Fatal("stale delivery", err)
	}
	cp.CoreVersion = 0
	j.memory.checkpoint = cp
	legacy, err := e.prepareMemoryBoundary(ctx, j, task, nil, false)
	if err != nil || len(legacy.Core) != 8 {
		t.Fatal("old marker suppressed core", err)
	}
}
func TestCorePendingRetriesAndSlotOverflow(t *testing.T) {
	mems := make([]core.MemoryEntry, 9)
	for i := range mems {
		id := fmt.Sprint("id", i)
		if i < 4 {
			id += strings.Repeat("<", 120)
		}
		mems[i] = core.MemoryEntry{ID: id, Revision: 1, Content: "test", Verification: core.VerificationValidated}
	}
	pack := func(cp memoryCheckpoint) memoryBoundary {
		p := memoryBoundary{next: cloneMemoryCheckpoint(cp)}
		p.next.Initialized = true
		attachCoreMemories(&core.Task{}, cp, &p, mems, func(core.MemoryEntry) *memoryFreshness { return nil })
		return p
	}
	first := pack(memoryCheckpoint{})
	if len(first.next.CorePending) == 0 || first.next.Pins["id7"] == 0 || first.next.Pins["id8"] != 0 || first.Core.packedBytes() > 2048 {
		t.Fatal(first.next)
	}
	second := pack(first.next)
	if len(second.Core) != len(first.next.CorePending) || len(second.next.CorePending) != 0 || len(second.next.CoreProvided) != 8 || len(second.overflow) != 1 || second.overflow[0].Reason != "slot_limit" {
		t.Fatal(second.next, second.overflow)
	}
	if third := pack(second.next); len(third.Core) != 0 {
		t.Fatal("repeated overflow")
	}
}
func TestStageFailureDropsAllExposuresAndRecovers(t *testing.T) {
	for _, kind := range []string{"core", "ordinary", "both"} {
		t.Run(kind, func(t *testing.T) {
			e, s, task := memoryFixture(t)
			ctx := context.Background()
			p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
			task.Title = "clipboard permission"
			j := &job{taskID: task.ID, runID: "marker"}
			e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
			j.memory.compactions = 4
			for _, k := range []string{"core", "ordinary"} {
				if kind == "both" || kind == k {
					addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Kind: k, Title: task.Title, Content: "marker_secret " + k, SourceEnvironment: memoryEnvironment(p)})
				}
			}
			packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
			if err != nil || len(packet.inputReferences()) == 0 {
				t.Fatal(err)
			}
			if ok := e.stageMemoryPrompt(ctx, j, sessionPlan{}, sessionMarker{}, packet); len(ok.inputReferences()) == 0 {
				t.Fatal("dirless marker suppressed recall")
			}
			path := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			packet.Invalidated = []core.InputReference{{ID: "old"}}
			bad := e.stageMemoryPrompt(ctx, j, sessionPlan{dir: path}, sessionMarker{}, packet)
			if bad.compactions != 4 || !bad.Recheck || bad.Core != nil || bad.References != nil || bad.Invalidated != nil || bad.next.Core != "" || len(bad.next.CoreProvided)+len(bad.next.CorePending)+len(bad.next.Pins) != 0 || !bad.next.Refresh || !bad.next.Overflow || strings.Contains(bad.appendTo(""), "marker_secret") {
				t.Fatal(bad)
			}
			e.acceptMemoryBoundary(j, bad)
			e.recordAcceptedBoundary(task.ID, j.runID, 1, bad)
			events, err := s.ListEvents(ctx, task.ID, 0, 30)
			if err != nil || len(events) != 1 || !strings.Contains(events[0].Payload, "session_checkpoint_unavailable") {
				t.Fatal(events, err)
			}
			retry, err := e.prepareMemoryBoundary(ctx, j, task, p, false)
			if err != nil {
				t.Fatal(err)
			}
			retry = e.stageMemoryPrompt(ctx, j, sessionPlan{dir: filepath.Join(t.TempDir(), "private-history"), id: "recovered"}, sessionMarker{}, retry)
			if len(retry.inputReferences()) != len(packet.inputReferences()) {
				t.Fatal("recovery failed")
			}
		})
	}
}

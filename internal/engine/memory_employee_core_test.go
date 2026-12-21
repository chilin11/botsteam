package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestEmployeeCoreShortTurnCheckpointAndReceipt(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := t.Context()
	task.Title = "继续"
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	j := &job{taskID: task.ID, runID: "pin-run"}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	if err := s.CreateRun(ctx, &core.Run{ID: j.runID, TaskID: task.ID, EmployeeID: task.AssignedEmployeeID}); err != nil {
		t.Fatal(err)
	}
	a := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: p.ID, PinTier: core.MemoryPinSummary, Title: "private-title", Summary: "Check missing/file.go first.", Content: "private-body", Verification: core.VerificationRecorded})
	b := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: a.EmployeeID, PinTier: core.MemoryPinTitle, Title: "generic-title", Summary: "hidden-conclusion", Content: "hidden-body"})
	get := func() memoryBoundary {
		t.Helper()
		v, err := e.prepareMemoryBoundary(ctx, j, task, p, false)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := get()
	wire := first.appendTo("base")
	if len(first.EmployeeCore) != 2 || !first.EmployeeCore[0].Stale || first.EmployeeCore[0].Summary != a.Summary || first.EmployeeCore[0].Trust != "bot_recorded_unverified" || first.EmployeeCore[1].Title != b.Title || !first.EmployeeCore[1].ReadRequired || len(first.inputReferences()) != 0 || !strings.Contains(wire, `"employee_core"`) || strings.Contains(wire, "hidden-") || strings.Contains(wire, a.Content) || strings.Contains(wire, "missing_paths") {
		t.Fatal(wire)
	}
	if cp, _ := e.memorySnapshot(j); len(cp.EmployeeCoreProvided) != 0 || len(get().EmployeeCore) != 2 {
		t.Fatal("unaccepted packet was reused")
	}
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	failed := e.stageMemoryPrompt(ctx, j, sessionPlan{dir: blocked}, sessionMarker{}, first)
	if !failed.checkpointFailed || len(failed.EmployeeCore)+len(failed.next.EmployeeCoreProvided)+len(failed.employeeReceipt.EmployeeCore) > 0 || strings.Contains(failed.appendTo(""), a.ID) {
		t.Fatal("marker failure retained pin")
	}
	cp := e.acceptMemoryBoundary(j, first)
	e.recordAcceptedBoundary(task.ID, j.runID, 1, first)
	if len(cp.EmployeeCoreProvided) != 2 || cp.Pins[b.ID] != 1 || cp.EmployeeCore == "" || get().appendTo("base") != "base" {
		t.Fatal(cp)
	}
	raw, _ := json.Marshal(cp)
	if strings.Contains(string(raw), a.Title) || strings.Contains(string(raw), a.Summary) {
		t.Fatal(string(raw))
	}
	cp.EmployeeCoreProvided[0].ID = "bad"
	if len(get().EmployeeCore) > 0 {
		t.Fatal("checkpoint slices shared")
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Type == "memory_recalled" || strings.Contains(ev.Payload, a.Title) || strings.Contains(ev.Payload, a.Summary) {
			t.Fatal(ev)
		}
	}
	status, err := s.EmployeeCoreStatus(ctx, p.ID, a.EmployeeID, task.ID)
	if err != nil || status.LastBoundary == nil || status.LastBoundary.PackedBytes != first.EmployeeCore.packedBytes() || status.Items[0].Delivery != "summary" || status.Items[1].Delivery != "title" {
		t.Fatal(err, status)
	}
	if m, err := s.GetMemory(ctx, a.ID); err != nil || m.AccessCount != 0 {
		t.Fatal(m, err)
	}
	changed := "Check the revision."
	if _, err := s.UpdateMemoryMetadata(ctx, a.ID, store.MemoryMetadata{ProjectID: p.ID, ExpectedRevision: 1, Summary: &changed}); err != nil {
		t.Fatal(err)
	}
	delta := get()
	if len(delta.EmployeeCore) != 1 || delta.EmployeeCore[0].ID != a.ID || delta.EmployeeCore[0].Revision != 2 || len(delta.Invalidated) != 1 || len(delta.employeeReceipt.EmployeeCore) != 1 {
		t.Fatal(delta.appendTo(""))
	}
	e.acceptMemoryBoundary(j, delta)
	j.memory.checkpoint.EmployeeCoreVersion = 0
	if len(get().EmployeeCore) != 2 {
		t.Fatal("legacy marker suppressed delivery")
	}
	e.acceptMemoryBoundary(j, get())
	j.memory.checkpoint.Refresh = true
	if len(get().EmployeeCore) != 2 {
		t.Fatal("compaction did not resend")
	}
}

func TestEmployeeCoreIndependentBudgetsAndRetry(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := t.Context()
	task.Title = "quartz clipboard permission"
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	env := memoryEnvironment(p)
	j := &job{taskID: task.ID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	for i := range 12 {
		tier := core.MemoryPinTitle
		if i < 4 {
			tier = core.MemoryPinSummary
		}
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: p.ID, PinTier: tier, Title: task.Title + strings.Repeat("<&", 115), Content: fmt.Sprintf("pinned quartz clipboard permission %d", i), Summary: strings.Repeat("<", 120), SourceEnvironment: env})
	}
	for i := range 8 {
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, Kind: "core", ProjectID: p.ID, Title: task.Title, Content: fmt.Sprint(i) + strings.Repeat("中\"<&", 400), SourceEnvironment: env})
	}
	for i := range 4 {
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Title: task.Title, Content: fmt.Sprint(i) + strings.Repeat("中", 190), SourceEnvironment: env})
	}
	seen := map[string]bool{}
	for round := range 3 {
		packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
		if err != nil {
			t.Fatal(err)
		}
		total := len(packet.appendTo(""))
		project, personal := packet.Core.packedBytes(), packet.EmployeeCore.packedBytes()
		if total > 6144 || project > 2048 || personal > 1024 || total-personal-project > 3072 {
			t.Fatalf("%d %d %d", total, project, personal)
		}
		for _, r := range packet.References {
			if packet.employeeSkip[r.ID] {
				t.Fatal("pinned bypassed budget")
			}
		}
		if round == 0 && (len(packet.Core) != 8 || len(packet.References) == 0 || len(packet.next.EmployeeCorePending) == 0 || len(packet.next.EmployeeCorePending) != len(packet.employeeReceipt.EmployeeOverflow)) {
			t.Fatal(packet.next)
		}
		if round > 0 && len(packet.Core) > 0 {
			t.Fatal("project core resent")
		}
		if round == 2 && len(packet.EmployeeCore) > 0 {
			t.Fatal("unexpected redelivery")
		}
		for _, row := range packet.EmployeeCore {
			if seen[row.ID] {
				t.Fatal("duplicate", row.ID)
			}
			seen[row.ID] = true
		}
		cp := e.acceptMemoryBoundary(j, packet)
		if len(cp.EmployeeCorePending) > 0 {
			cp.EmployeeCorePending[0].ID = "changed"
			if j.memory.checkpoint.EmployeeCorePending[0].ID == "changed" {
				t.Fatal("pending alias")
			}
		}
	}
	if len(seen) != 12 {
		t.Fatal(len(seen))
	}
}

func TestEmployeeCoreCrossProjectPrivacyAndOff(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := t.Context()
	source, err := s.ResolveDirectorylessProject(ctx, task.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	task.Title = "electron clipboard permission"
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	m := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: source.ID, Title: task.Title + " PRIVATE_TITLE", Summary: "PRIVATE_SUMMARY", Content: "PRIVATE_BODY", PinTier: core.MemoryPinSummary})
	j := &job{taskID: task.ID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	get := func() memoryBoundary {
		t.Helper()
		v, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := get()
	b, _ := json.Marshal(first.EmployeeCore)
	if string(b) != fmt.Sprintf(`[{"id":%q,"revision":1,"representation":"ref_only","read_required":true}]`, m.ID) || len(first.References) > 0 || first.employeeReceipt.EmployeeCore[0].PinTier != "" {
		t.Fatal(string(b), first.employeeReceipt)
	}
	e.acceptMemoryBoundary(j, first)
	if _, err = s.SetProjectMemoryPolicy(ctx, p.ID, store.MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	second := get()
	if len(second.EmployeeCore) != 1 || second.EmployeeCore[0].Summary != m.Summary || strings.Contains(second.appendTo(""), "PRIVATE_TITLE") || strings.Contains(second.appendTo(""), m.Content) || len(second.References) > 0 {
		t.Fatal(second.appendTo(""))
	}
	e.acceptMemoryBoundary(j, second)
	j.memory.receipts[m.ID] = m.Revision // tool receipt before revocation, already audited
	if _, err = s.SetProjectMemoryPolicy(ctx, p.ID, store.MemoryOff, 1); err != nil {
		t.Fatal(err)
	}
	off := get()
	audit, _ := json.Marshal(off.employeeReceipt)
	marker, _ := json.Marshal(e.acceptMemoryBoundary(j, off))
	if !off.Recheck || strings.Contains(off.appendTo("")+string(audit)+string(marker), m.ID) {
		t.Fatal(off.appendTo(""), string(audit), string(marker))
	}
}

func TestEmployeeCoreCeilingsAndSlotLimits(t *testing.T) {
	task := &core.Task{ProjectID: "receiver", AssignedEmployeeID: "self"}
	snap := store.EmployeeCoreSnapshot{Policy: store.MemoryPolicy{ProjectID: task.ProjectID, CrossProject: store.MemorySummary}}
	for i := range 6 {
		row := store.EmployeeCoreRow{MemoryRef: store.MemoryRef{ID: fmt.Sprintf("id%d", i), Revision: 1}, EmployeeID: "self", Title: "title", PinTier: core.MemoryPinSummary, Representation: "summary", Verification: core.VerificationRecorded, CrossProject: i == 0}
		row.EffectiveSummary = strings.Repeat("<", 120)
		if i == 5 {
			row.EmployeeID = "peer"
		}
		snap.Items = append(snap.Items, row)
	}
	var packet memoryBoundary
	attachEmployeeCore(task, memoryCheckpoint{}, &packet, snap, func(core.MemoryEntry) *memoryFreshness { return nil })
	if len(packet.EmployeeCore) != 4 || len(packet.employeeReceipt.EmployeeOverflow) != 1 || packet.employeeReceipt.EmployeeOverflow[0].Reason != "slot_limit" || packet.EmployeeCore[0].Representation != refOnly || packet.EmployeeCore[1].Representation != "title" || packet.employeeReceipt.EmployeeCore[0].PinTier != "" {
		t.Fatal(packet.EmployeeCore, packet.employeeReceipt)
	}
	snap.Policy.CrossProject = store.MemoryOff
	if employeeCeiling(task, snap.Policy, snap.Items[0]) != "" {
		t.Fatal("off admitted foreign row")
	}
}

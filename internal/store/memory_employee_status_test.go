package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestEmployeeCoreStatusIdentityAndIncrementalACK(t *testing.T) {
	ctx := t.Context()
	s, task, foreign := employeeReadFixture(t)
	peer := memoryTask(t, s, "peer", task.ProjectID, "bot_reviewer")
	other := memoryTask(t, s, "other", task.ProjectID, task.AssignedEmployeeID)
	different := memoryTask(t, s, "different", foreign, task.AssignedEmployeeID)
	for _, owner := range []*core.Task{task, peer, other, different} {
		if err := s.CreateRun(ctx, &core.Run{ID: "run-" + owner.ID, TaskID: owner.ID, EmployeeID: owner.AssignedEmployeeID}); err != nil {
			t.Fatal(err)
		}
	}
	local := employeeReadPin(t, s, task, task.ProjectID, "own", core.MemoryPinSummary)
	cross := employeeReadPin(t, s, task, foreign, "cross", core.MemoryPinTitle)
	read := func(taskID string) EmployeeCoreStatus {
		t.Helper()
		v, err := s.EmployeeCoreStatus(ctx, task.ProjectID, task.AssignedEmployeeID, taskID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := s.EmployeeCoreStatus(ctx, task.ProjectID, task.AssignedEmployeeID, peer.ID); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	if _, err := s.EmployeeCoreStatus(ctx, task.ProjectID, "missing", ""); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	makeReceipt := func(round, packed int, rev int64, rows, overflow []EmployeeExposure) string {
		t.Helper()
		b, err := json.Marshal(struct {
			Round int `json:"round"`
			EmployeeBoundaryReceipt
		}{round, EmployeeBoundaryReceipt{EmployeeCoreVersion, packed, 1024, 12, rev, rows, overflow}})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	record := func(owner *core.Task, run, kind, payload string) {
		t.Helper()
		if _, err := s.RecordEvent(ctx, owner.ID, "run-"+run, kind, payload); err != nil {
			t.Fatal(err)
		}
	}
	localRow := EmployeeExposure{ID: local.ID, Revision: 1, Representation: "title", PinTier: local.PinTier, Reason: "byte_budget"}
	foreignRow := EmployeeExposure{ID: cross.ID, Revision: 1, Representation: "ref_only", Reason: "policy_ref_only"}
	first := makeReceipt(1, 237, 0, []EmployeeExposure{localRow, foreignRow}, nil)
	record(task, task.ID, "run_prompt_input", first)
	record(task, peer.ID, "memory_boundary", first)
	record(peer, peer.ID, "memory_boundary", first)
	record(different, different.ID, "memory_boundary", first)
	for _, bad := range []string{"{", strings.Replace(first, `"round":1`, `"round":0`, 1), strings.Replace(first, `"employee_core_version":1`, `"employee_core_version":2`, 1), strings.Replace(first, `"revision":1`, `"revision":0`, 1), strings.Replace(first, `"revision":1`, `"revision":9`, 1), makeReceipt(3, 1025, 0, []EmployeeExposure{localRow}, nil), makeReceipt(3, 120, 0, []EmployeeExposure{localRow, localRow}, nil)} {
		record(task, task.ID, "memory_boundary", bad)
	}
	status := read("")
	if status.LastBoundary != nil || status.Items[0].Delivery != "unknown" || status.Counts != (EmployeeCoreCounts{1, 1, 2}) || status.Limits != (EmployeeCoreCounts{4, 8, 12}) || status.BudgetBytes != 1024 {
		t.Fatal(status)
	}
	record(task, task.ID, "memory_boundary", first)
	record(task, task.ID, "memory_boundary", makeReceipt(2, 0, 0, nil, nil))
	status = read("")
	if status.LastBoundary == nil || status.LastBoundary.PackedBytes != 237 || status.Items[0].Reason != "byte_budget" || status.Items[0].Delivery != "title" || status.Items[1].Reason != "policy_ref_only" || status.Items[1].Delivery != "ref_only" {
		t.Fatal(status)
	}
	record(other, other.ID, "memory_boundary", makeReceipt(3, 0, 0, nil, []EmployeeExposure{{ID: cross.ID, Revision: 1, Reason: "byte_budget"}}))
	status = read("")
	if status.LastBoundary.TaskID != other.ID || status.LastBoundary.PackedBytes != 0 || status.Items[0].Delivery != "title" || status.Items[1].Delivery != "overflow" {
		t.Fatal(status)
	}
	if read(task.ID).Items[1].Delivery != "ref_only" {
		t.Fatal("task filter lost")
	}
	text := "new conclusion"
	if _, err := s.UpdateMemoryMetadata(ctx, local.ID, MemoryMetadata{ProjectID: task.ProjectID, ExpectedRevision: 1, Summary: &text}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	status = read(task.ID)
	if status.Items[0].Delivery != "pending" || status.Items[0].ProvidedRevision != 1 || status.Items[1].Delivery != "pending" {
		t.Fatal(status)
	}
	foreignRow.PinTier, foreignRow.Representation, foreignRow.Reason = cross.PinTier, "title", ""
	record(task, task.ID, "memory_boundary", makeReceipt(4, 111, 1, []EmployeeExposure{foreignRow}, nil))
	status = read("")
	if status.Items[1].Delivery != "title" || status.Items[1].Reason != "policy_summary" {
		t.Fatal(status)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemoryOff, 1); err != nil {
		t.Fatal(err)
	}
	status = read("")
	if status.Items[1].Delivery != "blocked" || status.Items[1].Reason != "policy_off" || status.Counts.Total != 2 || status.Items[1].EffectiveSummary != cross.Summary {
		t.Fatal(status)
	}
	raw, _ := json.Marshal(status)
	if strings.Contains(string(raw), "Body never sent") || strings.Contains(string(raw), "evidence never sent") {
		t.Fatal(string(raw))
	}
}

func TestMemoryProjectCoreAndResolveExcerpt(t *testing.T) {
	s, task, _ := employeeReadFixture(t)
	ctx := t.Context()
	m := putMemory(t, s, core.MemoryEntry{ProjectID: task.ProjectID, Scope: core.ScopeProject, Kind: CoreMemoryKind, Verification: core.VerificationValidated, Content: "First sentence. Private remainder."})
	v, err := s.ProjectCoreStatus(ctx, task.ProjectID, task.ID)
	if err != nil || len(v.Items) != 1 || v.Items[0].EffectiveSummary != "First sentence." || v.Items[0].SummarySource != "content_excerpt" {
		t.Fatal(v, err)
	}
	text := "Authored."
	if _, err = s.UpdateMemoryMetadata(ctx, m.ID, MemoryMetadata{ProjectID: m.ProjectID, ExpectedRevision: 1, Summary: &text}); err != nil {
		t.Fatal(err)
	}
	refs, err := s.ResolveMemories(ctx, task.ProjectID, task.ID, []MemoryRef{{m.ID, 1}, {m.ID, 2}})
	if err != nil || refs[0].EffectiveSummary != "First sentence." || refs[1].EffectiveSummary != text || refs[1].SummarySource != "authored" {
		t.Fatal(refs, err)
	}
}

func TestEmployeeCoreDirectorylessSource(t *testing.T) {
	s, task, _ := employeeReadFixture(t)
	ctx := t.Context()
	direct, err := s.ResolveDirectorylessProject(ctx, task.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	pin := employeeReadPin(t, s, task, direct.ID, "personal", core.MemoryPinTitle)
	snap, err := s.EmployeeCoreForTask(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID)
	if err != nil || len(snap.Items) != 1 || !snap.Items[0].CrossProject || snap.Items[0].Representation != MemoryRefOnly {
		t.Fatal(snap, err)
	}
	status, err := s.EmployeeCoreStatus(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID)
	if err != nil || status.Items[0].SourceProjectName != "no-workspace" || status.Items[0].ProjectID != direct.ID {
		t.Fatal(status, err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET project_id='old-source' WHERE id=?`, pin.ID); err != nil {
		t.Fatal(err)
	}
	status, err = s.EmployeeCoreStatus(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID)
	if err != nil || status.Items[0].SourceProjectName != "" || status.Items[0].ProjectID != "old-source" {
		t.Fatal(status, err)
	}
}

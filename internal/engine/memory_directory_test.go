package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestMemoryDirectoryRuntimeReadOnly(t *testing.T) {
	e, s, parent := memoryFixture(t)
	ctx := t.Context()
	task := &core.Task{ID: "list-only", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: parent.AssignedEmployeeID, ReadOnly: true, Mode: core.ModeDirect, Title: "reader"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeTask, ProjectID: task.ProjectID, TaskID: task.ID, Title: strings.Repeat("中<&", 75), Content: fmt.Sprintf("PRIVATE_BODY %d", i), Summary: "PRIVATE_SUMMARY", Evidence: "PRIVATE_EVIDENCE"})
	}
	j := &job{taskID: task.ID, runID: "list", runProvider: core.ACPProviderID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	invoke := func(args string) (any, error) {
		return e.RuntimeTool(WithRuntimeRun(ctx, j.runID), task.ID, "memory_list", json.RawMessage(args))
	}
	for _, invalid := range []string{`null`, `{} {}`, `{"limit":null}`, `{"limit":0}`, `{"limit":21}`, `{"scope":""}`, `{"scope":"other"}`, `{"offset":-1}`, `{"include_archived":1}`, `{"employee_id":"other"}`, `{"project_id":"other"}`, `{"all_projects":true}`, `{"verification":"candidate"}`, `{"task_id":"other"}`} {
		if _, err := invoke(invalid); !errors.Is(err, store.ErrMemoryInput) {
			t.Fatal(invalid, err)
		}
	}
	offset := 0
	seen := map[string]bool{}
	for {
		v, err := invoke(fmt.Sprintf(`{"scope":"task","limit":20,"offset":%d}`, offset))
		if err != nil {
			t.Fatal(err)
		}
		page := v.(store.MemoryDirectoryPage)
		raw, _ := json.Marshal(page)
		if len(raw) > 2048 || strings.Contains(string(raw), "PRIVATE") || page.NextOffset <= offset {
			t.Fatal(string(raw))
		}
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatal("duplicate")
			}
			seen[item.ID] = true
			if m, err := s.GetMemory(ctx, item.ID); err != nil || m.AccessCount != 0 {
				t.Fatal(m, err)
			}
		}
		offset = page.NextOffset
		if !page.HasMore {
			break
		}
	}
	if len(seen) != 6 || len(j.memory.checkpoint.Pins) != 0 {
		t.Fatal(seen, j.memory.checkpoint)
	}
	if events, err := s.ListEvents(ctx, task.ID, 0, 20); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
	for _, name := range []string{"memory_save", "memory_forget"} {
		if _, err := e.RuntimeTool(ctx, task.ID, name, json.RawMessage(`{}`)); !errors.Is(err, store.ErrMemoryDenied) {
			t.Fatal(name, err)
		}
	}
}

func TestEmployeeCoreRuntimeSaveMetadataAndDrift(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := t.Context()
	save := func(args string) (map[string]any, error) {
		v, err := e.RuntimeTool(ctx, task.ID, "memory_save", json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		return v.(map[string]any), nil
	}
	first, err := save(`{"title":"pin","content":"original","pin_tier":"title","summary":"conclusion"}`)
	if err != nil || first["pin_tier"] != core.MemoryPinTitle {
		t.Fatal(first, err)
	}
	id := first["id"].(string)
	next, err := save(fmt.Sprintf(`{"title":"pin","content":"original","pin_tier":"summary","replaces_id":%q,"expected_revision":1}`, id))
	if err != nil || next["id"] != id || next["change_type"] != "metadata" || next["revision"] != 2 || next["pin_tier"] != core.MemoryPinSummary {
		t.Fatal(next, err)
	}
	replace := fmt.Sprintf(`{"title":"pin","content":"new","replaces_id":%q,"expected_revision":2`, id)
	var bad *store.MemoryInputError
	if _, err := save(replace + `}`); !errors.As(err, &bad) || bad.Reason != "summary_sync_required" {
		t.Fatal(err)
	}
	repaired, err := save(replace + `,"summary_confirmed":true}`)
	if err != nil || repaired["id"] == id {
		t.Fatal(repaired, err)
	}
	row, err := s.GetMemory(ctx, repaired["id"].(string))
	if err != nil || row.Summary != "conclusion" || row.PinTier != core.MemoryPinSummary || row.Verification != core.VerificationRecorded {
		t.Fatal(row, err)
	}
	for _, args := range []string{`{"scope":"project","pin_tier":"title","title":"pin","content":"attempt"}`, `{"title":"pin","content":"attempt","confirm":true}`, `{"title":"pin","content":"attempt","summary":"first. second."}`} {
		if _, err := save(args); !errors.Is(err, store.ErrMemoryInput) {
			t.Fatal(args, err)
		}
	}
}

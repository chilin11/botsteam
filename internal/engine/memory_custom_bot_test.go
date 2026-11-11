package engine

import (
	"context"
	"encoding/json"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestCustomBotMemoryFollowsStableIdentityAcrossProjectsAndModels(t *testing.T) {
	e, s, _ := memoryFixture(t)
	ctx := context.Background()
	bot := &core.Employee{ID: "emp_custom_unseeded", Name: "My custom specialist", Role: "custom-specialist", ModelID: "initial-model"}
	if err := s.UpsertEmployee(ctx, bot); err != nil {
		t.Fatal(err)
	}
	p := &core.Project{ID: "custom-memory-project", Name: "Other project", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	first := &core.Task{ID: "task_custom_first", ProjectID: "proj_botsteam", AssignedEmployeeID: bot.ID, Title: "custommemory lesson", Mode: core.ModeDirect}
	second := &core.Task{ID: "task_custom_second", ProjectID: p.ID, AssignedEmployeeID: bot.ID, Title: "custommemory lesson", Mode: core.ModeDirect}
	outsider := &core.Task{ID: "task_custom_outsider", ProjectID: p.ID, AssignedEmployeeID: "bot_leader", Title: "custommemory lesson", Mode: core.ModeLeader}
	for _, task := range []*core.Task{first, second, outsider} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := e.RuntimeTool(ctx, first.ID, "memory_save", json.RawMessage(`{"title":"custommemory lesson","content":"custommemory original lesson","aliases":["自定义经验"]}`))
	if err != nil {
		t.Fatal(err)
	}
	id := saved.(map[string]any)["id"].(string)
	m, _ := s.GetMemory(ctx, id)
	if m.EmployeeID != bot.ID || m.Verification != core.VerificationRecorded {
		t.Fatalf("custom Bot identity/trust: %+v", m)
	}
	recall := func(task *core.Task) []recalledMemory {
		t.Helper()
		out, err := e.RuntimeTool(ctx, task.ID, "memory_search", json.RawMessage(`{"query":"custommemory"}`))
		if err != nil {
			t.Fatal(err)
		}
		return out.([]recalledMemory)
	}
	if found := recall(second); len(found) != 1 || found[0].ID != id || found[0].ProjectID != first.ProjectID {
		t.Fatalf("custom cross-project recall: %+v", found)
	}
	if found := recall(outsider); len(found) != 0 {
		t.Fatalf("Leader read custom private experience: %+v", found)
	}
	bot.Name, bot.ModelID, bot.ProviderID = "Renamed custom Bot", "different-model", "different-provider"
	if err = s.UpsertEmployee(ctx, bot); err != nil {
		t.Fatal(err)
	}
	if found := recall(second); len(found) != 1 || found[0].ID != id {
		t.Fatal("rename/model change lost custom Bot memory")
	}
	args, _ := json.Marshal(map[string]any{"title": "custommemory lesson", "content": "custommemory corrected lesson", "replaces_id": id, "expected_revision": 1})
	corrected, err := e.RuntimeTool(ctx, second.ID, "memory_save", args)
	if err != nil {
		t.Fatalf("custom cross-project correction: %v", err)
	}
	currentID := corrected.(map[string]any)["id"].(string)
	old, _ := s.GetMemory(ctx, id)
	if old.Verification != core.VerificationStale {
		t.Fatal("custom correction did not archive old reference")
	}
	list, err := s.ListMemories(ctx, store.MemoryFilter{Scope: core.ScopeEmployee, EmployeeID: bot.ID, AllEmployeeProjects: true})
	if err != nil || len(list) != 2 {
		t.Fatalf("custom Bot management lost records: %+v %v", list, err)
	}
	j := &job{taskID: second.ID, runID: "custom-memory-run"}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	packet, err := e.prepareMemoryBoundary(ctx, j, second, p, true)
	if err != nil || len(packet.References) != 1 || packet.References[0].ID != currentID {
		t.Fatalf("custom Bot startup recall: %+v %v", packet, err)
	}
	args, _ = json.Marshal(map[string]any{"id": currentID, "revision": 1})
	if _, err = e.RuntimeTool(ctx, second.ID, "memory_forget", args); err != nil {
		t.Fatalf("custom forget: %v", err)
	}
	if found := recall(second); len(found) != 0 {
		t.Fatal("archived custom experience still recalled")
	}
}

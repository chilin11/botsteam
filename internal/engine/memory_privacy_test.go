package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestCrossProjectMemoryPrivacyAndRevocation(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	task.Title = "Electron clipboard permission prompt"
	source := &core.Project{ID: "PRIVATE_origin", Name: "PRIVATE_name", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err := s.UpsertProject(ctx, source); err != nil {
		t.Fatal(err)
	}
	m := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: source.ID, EmployeeID: task.AssignedEmployeeID, Title: task.Title + " PRIVATE_title", Content: "PRIVATE_body" + strings.Repeat("中<&", 600), Evidence: "PRIVATE_evidence", Aliases: []string{"PRIVATE_alias"}, SourceEnvironment: "PRIVATE_env"})
	j := &job{taskID: task.ID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(packet.References)
	want := fmt.Sprintf(`[{"id":%q,"revision":1,"representation":"ref_only","read_required":true}]`, m.ID)
	if string(raw) != want || strings.Contains(packet.appendTo(""), "PRIVATE_") || len(packet.inputReferences()) != 0 || packet.next.Pins[m.ID] != 1 {
		t.Fatalf("leaky reference: %.240s", raw)
	}
	if rows := searchFixtureMemory(t, e, task, task.Title); len(rows) != 1 || rows[0].ID != m.ID {
		t.Fatal("default disabled manual search")
	}
	ref := memoryReference{m.ID, 1}
	page, err := e.readMemoryPage(ctx, task, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	cursor := page.([]memoryPage)[0].NextCursor
	if cursor == "" {
		t.Fatal("expected another page")
	}
	if _, err = s.SetProjectMemoryPolicy(ctx, p.ID, "summary", 0); err != nil {
		t.Fatal(err)
	}
	summary, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(summary.References) != 1 || !strings.Contains(summary.appendTo(""), "PRIVATE_body") || len([]rune(summary.References[0].Content)) > 120 {
		t.Fatal("summary", err)
	}
	if similar, err := s.SimilarTaskMemories(ctx, p.ID, task.AssignedEmployeeID, task.ID, m.Title, m.Content+" extra", 3); err != nil || len(similar) != 1 {
		t.Fatal("missing near duplicate before off", err)
	}
	e.acceptMemoryBoundary(j, summary)
	if _, err = s.SetProjectMemoryPolicy(ctx, p.ID, "off", 1); err != nil {
		t.Fatal(err)
	}
	off, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(off.References) != 0 || off.next.Pins[m.ID] != 0 || strings.Contains(off.appendTo(""), "PRIVATE_") || strings.Contains(off.appendTo(""), m.ID) {
		t.Fatal("old pin survived", err)
	}
	if rows := searchFixtureMemory(t, e, task, task.Title); len(rows) != 0 {
		t.Fatal("lexical leak")
	}
	if _, err = e.readMemoryPage(ctx, task, ref, cursor); !errors.Is(err, store.ErrMemoryNotFound) {
		t.Fatal("cursor leak", err)
	}
	if similar, err := s.SimilarTaskMemories(ctx, p.ID, task.AssignedEmployeeID, task.ID, m.Title, m.Content+" extra", 3); err != nil || len(similar) != 0 {
		t.Fatal("related memory leak", err)
	}
	addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Title: "known", Content: "local"})
	called := false
	e.opts.MemorySemantic = newMemorySemantic(func(_ context.Context, input []string) ([][]float32, error) {
		called = true
		for _, text := range input {
			if strings.Contains(text, "PRIVATE_") {
				t.Error("private candidate encoded")
			}
		}
		return nil, errors.New("stop")
	}, 0.5)
	searchFixtureMemory(t, e, task, "semantic probe")
	if !called {
		t.Fatal("missing encoder probe")
	}
	old := sessionPlan{id: "previous", file: "private.jsonl", kind: sessionNewTurn, marker: sessionMarker{ACPSessionID: "old-acp", Memory: &summary.next}}
	plan, err := e.prepareMainHandover(ctx, task, p, &core.Employee{}, old, "")
	if err != nil || plan.file != "" || plan.id == old.id || plan.kind != sessionFresh || plan.marker.Memory != nil || plan.marker.ACPSessionID != "" {
		t.Fatal("inherited old history", err)
	}
	plan.marker = nextSessionMarker(task, plan, "", "", "", false)
	if again, err := e.prepareMainHandover(ctx, task, p, &core.Employee{}, plan, ""); err != nil || again.id != plan.id {
		t.Fatal("strict epoch was not reusable", err)
	}
}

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

func TestMemoryStartupFiltersBeforeRankingLimit(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	task.Title = "recallstack wrapper"
	env := memoryEnvironment(p)
	j := &job{taskID: task.ID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	add := func(title, content, source string) *core.MemoryEntry {
		t.Helper()
		m := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Title: title, Content: content,
			SourceEnvironment: source, Verification: core.VerificationValidated}
		if err := s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	valid := add("recallstack", "wrapper current", env)
	// Each pool can independently fill the old Top100.
	for i := range 100 {
		add(task.Title, fmt.Sprintf("recallstack wrapper unknown %d", i), "")
		pinned := add(task.Title, fmt.Sprintf("recallstack wrapper pinned %d", i), env)
		addMemoryPin(&j.memory.checkpoint, pinned.ID, pinned.Revision)
	}
	packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(packet.References) != 1 || packet.References[0].ID != valid.ID || len(packet.appendTo("")) > memoryStartupBudget {
		t.Fatalf("lost eligible startup reference: %+v (%v)", packet.References, err)
	}
}

func TestMemoryDeferredPagesLosslessAndRevoked(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	invoke := func(caller, name string, args any) (any, error) {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return e.RuntimeTool(ctx, caller, name, raw)
	}
	fields := map[string]string{"title": "recallvault wrapper", "content": strings.Repeat("界<&𐐀\n", 390) + "末尾约束：不要发布。", "evidence": strings.Repeat("<>&", 630) + "只在本机验收。"}
	source := &core.Project{ID: "recallvault-source", Name: "源项目 <A&B>", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err := s.UpsertProject(ctx, source); err != nil {
		t.Fatal(err)
	}
	sourceTask := &core.Task{ID: "recallvault-writer", ProjectID: source.ID, AssignedEmployeeID: task.AssignedEmployeeID, Title: fields["title"], Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, sourceTask); err != nil {
		t.Fatal(err)
	}
	saved, err := invoke(sourceTask.ID, "memory_save", fields)
	if err != nil {
		t.Fatal(err)
	}
	id := saved.(map[string]any)["id"].(string)
	ref := memoryReference{id, 1}
	row, err := invoke(task.ID, "memory_search", map[string]any{"query": fields["title"]})
	if err != nil || len(row.([]recalledMemory)) != 0 {
		t.Fatalf("legacy search contract changed: %v", err)
	}
	row, err = invoke(task.ID, "memory_search", map[string]any{"query": fields["title"], "allow_deferred": true})
	if err != nil || len(row.([]recalledMemory)) != 1 {
		t.Fatalf("oversized match did not become one reference: %v", err)
	}
	card := row.([]recalledMemory)[0]
	if card.ID != id || !card.ReadRequired || card.Content != "" || card.Evidence != "" {
		t.Fatalf("bad reference card: %v", card.Representation)
	}
	cardWire, _ := json.Marshal(row)
	if card.LearnedIn != source.Name || card.ProjectID != source.ID || len(cardWire) > knowledgeBudget {
		t.Errorf("deferred card: project=%q name=%q bytes=%d", card.ProjectID, card.LearnedIn, len(cardWire))
	}
	var cursor, firstNext string
	joined := map[string]string{}
	for pageNum := range 8 {
		result, err := invoke(task.ID, "memory_search", map[string]any{"ref": ref, "cursor": cursor})
		if err != nil {
			t.Fatal(err)
		}
		wire, _ := json.Marshal(result)
		p := result.([]memoryPage)[0]
		if len(wire) > knowledgeBudget || p.ID != id || p.Revision != ref.Revision || len(p.Parts) == 0 || !p.Done && (p.NextCursor == "" || p.NextCursor == cursor) {
			t.Fatalf("page %d failed to preserve revision/budget/progress", pageNum)
		}
		if p.LearnedIn != source.Name || p.ProjectID != source.ID {
			t.Errorf("page %d: project=%q name=%q", pageNum, p.ProjectID, p.LearnedIn)
		}
		for _, part := range p.Parts {
			if part.Offset != len(joined[part.Field]) {
				t.Fatalf("page %d has a gap or overlap", pageNum)
			}
			joined[part.Field] += part.Text
		}
		if pageNum == 0 {
			firstNext = p.NextCursor
		}
		if p.Done {
			cursor = ""
			break
		}
		cursor = p.NextCursor
	}
	if cursor != "" || firstNext == "" {
		t.Fatal("fixture did not finish bounded pagination")
	}
	for field, original := range fields {
		if joined[field] != original {
			t.Fatalf("%s changed during pagination", field)
		}
	}
	t.Run("long display name cannot displace the reference or its content", func(t *testing.T) {
		source.Name = strings.Repeat("<&源", 2000)
		if err := s.UpsertProject(ctx, source); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ caller, project, name string }{
			{task.ID, source.ID, store.BoundText(source.Name, 256)}, {sourceTask.ID, "", ""},
		} {
			for _, args := range []any{map[string]any{"query": fields["title"], "allow_deferred": true}, map[string]any{"ref": ref}} {
				value, err := invoke(tc.caller, "memory_search", args)
				if err != nil {
					t.Fatal(err)
				}
				wire, _ := json.Marshal(value)
				var rows []recalledMemory
				if err := json.Unmarshal(wire, &rows); err != nil || len(wire) > knowledgeBudget || len(rows) != 1 || rows[0].ID != id || rows[0].ProjectID != tc.project || rows[0].LearnedIn != tc.name {
					t.Fatalf("incorrect bounded source for %s: %d bytes", tc.caller, len(wire))
				}
			}
		}
	})
	other := *task
	other.ID, other.AssignedEmployeeID = "memory-other-owner", "bot_frontend"
	if err := s.CreateTask(ctx, &other); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(other.ID, "memory_search", map[string]any{"ref": ref, "cursor": firstNext}); !errors.Is(err, store.ErrMemoryNotFound) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := invoke(task.ID, "memory_search", map[string]any{"ref": ref, "cursor": "invalid"}); !errors.Is(err, errMemoryCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
	confirmed, err := s.ReviewMemory(ctx, id, source.ID, 1, core.VerificationValidated, "independent fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(task.ID, "memory_search", map[string]any{"ref": ref, "cursor": firstNext}); err == nil || !strings.Contains(err.Error(), "memory changed") {
		t.Fatalf("a changed revision did not reject the old page: %v", err)
	}
	if _, err := invoke(task.ID, "memory_search", map[string]any{"ref": memoryReference{id, confirmed.Revision}, "cursor": firstNext}); !errors.Is(err, errMemoryCursor) {
		t.Fatalf("an old revision's cursor spliced into the new detail: %v", err)
	}
	if _, err := s.ReviewMemory(ctx, id, source.ID, confirmed.Revision, core.VerificationStale, "retired"); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(task.ID, "memory_search", map[string]any{"ref": ref, "cursor": firstNext}); !errors.Is(err, store.ErrMemoryNotFound) {
		t.Fatalf("revoked page visible: %v", err)
	}
}

func TestMemoryPageReceiptsPinExposureWithoutCountingEveryPage(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	m := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "ref receipt", Content: "fixture", Verification: core.VerificationValidated}
	if err := s.SaveMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	j := &job{taskID: task.ID, runID: "page-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	receipt := func(representation string, done bool, count int) {
		t.Helper()
		body, _ := json.Marshal([]any{map[string]any{"id": m.ID, "revision": m.Revision, "representation": representation, "done": done}})
		raw, _ := json.Marshal(map[string]any{"toolName": "memory_search", "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": string(body)}}}})
		e.observeMemoryReceipt(task.ID, j.runID, "tool_execution_end", raw)
		read, err := s.GetMemory(ctx, m.ID)
		if err != nil || read.AccessCount != count || j.memory.checkpoint.Pins[m.ID] != m.Revision {
			t.Fatalf("unexpected delivered or pinned reference after %s/%t: %v", representation, done, err)
		}
	}
	receipt("card", false, 0)
	receipt("snippet", false, 0)
	receipt("deferred", false, 0)
	receipt("parts", false, 0)
	receipt("parts", true, 1)
	receipt("parts", true, 1)
}

// Strict function calling fills optional ref with placeholders; real sessions
// sent {"id":"","revision":1} or a stale ID beside a fresh query and every call
// failed with "use either a query or a memory ref, not both".
func TestMemorySearchIgnoresPlaceholderRef(t *testing.T) {
	e, _, task := memoryFixture(t)
	ctx := context.Background()
	invoke := func(args any) (any, error) {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return e.RuntimeTool(ctx, task.ID, "memory_search", raw)
	}
	saved, err := invoke(nil)
	if err == nil {
		t.Fatalf("empty request accepted: %v", saved)
	}
	raw, _ := json.Marshal(map[string]any{"title": "placeholdervault toolchain", "content": "Use Go 1.24 on the Linux host."})
	out, err := e.RuntimeTool(ctx, task.ID, "memory_save", raw)
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["id"].(string)
	for _, ref := range []map[string]any{{"id": "", "revision": 1}, {"id": " ", "revision": 1}, {"id": ":none", "revision": 1}, {"id": id, "revision": 1}} {
		got, err := invoke(map[string]any{"query": "placeholdervault toolchain", "ref": ref, "cursor": ""})
		if err != nil {
			t.Fatalf("ref %v: %v", ref, err)
		}
		rows, ok := got.([]recalledMemory)
		if !ok || len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("ref %v did not run the query: %#v", ref, got)
		}
	}
	// A fresh search must not return a different record's page (or fail on a
	// stale cursor) when a strict client also fills both optional fields.
	rows, staleErr := invoke(map[string]any{"query": "no_such_fixture_term", "ref": map[string]any{"id": id, "revision": 1}, "cursor": "stale_cursor"})
	if list, ok := rows.([]recalledMemory); staleErr != nil || !ok || len(list) != 0 {
		t.Fatalf("fresh search was routed to a stale page: %T, %v", rows, staleErr)
	}
	got, err := invoke(map[string]any{"query": "", "ref": map[string]any{"id": id, "revision": 1}, "cursor": ""})
	if err != nil {
		t.Fatal(err)
	}
	if pages, ok := got.([]memoryPage); !ok || len(pages) != 1 || pages[0].ID != id {
		t.Fatalf("real ref without query did not read the detail: %#v", got)
	}
	if got, err := invoke(map[string]any{"query": "placeholdervault toolchain", "ref": map[string]any{"id": "", "revision": 1}, "cursor": " "}); err != nil || len(got.([]recalledMemory)) != 1 {
		t.Fatalf("blank cursor placeholder blocked the query: %v", err)
	}
	if _, err := invoke(map[string]any{"query": "", "ref": map[string]any{"id": "", "revision": 1}, "cursor": ""}); err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("placeholder-only request should ask for a query: %v", err)
	}
}

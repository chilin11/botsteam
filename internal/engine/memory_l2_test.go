package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryL2QueryAndPagesReceipts(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := t.Context()
	m := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "titleonly", Content: "First paragraph. Check main.go migrationneedle v1.2.3. PRIVATE_REMAINDER " + strings.Repeat("<", 1400), Summary: "Read migration notes.", Evidence: "PRIVATE_EVIDENCE", Aliases: []string{"aliasneedle"}, SourceEnvironment: "PRIVATE_ENV"})
	j := &job{taskID: task.ID, runID: "l2-acp", runProvider: core.ACPProviderID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	invoke := func(data any) any {
		t.Helper()
		b, _ := json.Marshal(data)
		v, err := e.RuntimeTool(WithRuntimeRun(ctx, j.runID), task.ID, "memory_search", b)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	check := func(want int) {
		t.Helper()
		row, err := s.GetMemory(ctx, m.ID)
		if err != nil || row.AccessCount != want || j.memory.checkpoint.Pins[m.ID] != 1 {
			t.Fatal(err, row.AccessCount, want)
		}
	}
	for _, query := range []string{"migrationneedle", "titleonly", "aliasneedle"} {
		out := invoke(map[string]any{"query": query, "allow_deferred": true, "ref": memoryReference{m.ID, 99}, "cursor": "stale"}).([]recalledMemory)
		if len(out) != 1 || !out[0].ReadRequired || out[0].Summary != m.Summary || out[0].SummarySource != "authored" || out[0].ID != m.ID {
			t.Fatal(out)
		}
		if query == "migrationneedle" {
			if out[0].Representation != "snippet" || out[0].Snippet != "Check main.go migrationneedle v1.2.3." {
				t.Fatal(out)
			}
		} else if out[0].Representation != "card" || out[0].Snippet != "" {
			t.Fatal(out)
		}
		raw, _ := json.Marshal(out)
		for _, forbidden := range []string{"PRIVATE_", `"content":`, `"aliases":`, `"evidence":`, `"source_task_id":`, `"source_environment":`} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatal(string(raw))
			}
		}
		check(0)
	}
	ref := memoryReference{m.ID, 1}
	cursor := ""
	for round := range 8 {
		page := invoke(map[string]any{"ref": ref, "cursor": cursor}).([]memoryPage)[0]
		if page.Done {
			if round == 0 {
				t.Fatal("expected multiple pages")
			}
			check(1)
			invoke(map[string]any{"ref": ref, "cursor": cursor})
			check(1)
			break
		}
		check(0)
		cursor = page.NextCursor
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range events {
		if ev.Type == "memory_recalled" {
			var rows []MemoryRecallExposure
			if json.Unmarshal([]byte(ev.Payload), &rows) != nil || len(rows) != 1 || strings.Contains(ev.Payload, "migrationneedle") || strings.Contains(ev.Payload, m.Summary) {
				t.Fatal(ev)
			}
			got = append(got, rows[0].Representation)
		}
	}
	if strings.Join(got, ",") != "snippet,card,card,full" {
		t.Fatal(got)
	}
}

func TestMemoryL2RankAndBudget(t *testing.T) {
	var input []core.MemoryEntry
	for i := range 7 {
		row := core.MemoryEntry{ID: fmt.Sprintf("mem_%d", i), Revision: 1, Verification: core.VerificationRecorded, Title: strings.Repeat("<", 512), Summary: strings.Repeat("&", 120), Content: "前文。检查数据库迁移；不要发送后文。", Retrieval: &core.MemoryMatch{Method: "keyword", Fields: []string{"content"}}}
		input = append(input, row)
	}
	rows := packMemoryL2(input, "数据库迁移", &core.Task{}, memoryPacking{})
	b, _ := json.Marshal(rows)
	if len(rows) != 5 || len(b) > 6144 || rows[0].Snippet != "检查数据库迁移；" || rows[4].Representation != "deferred" {
		t.Fatal(len(b), rows)
	}
	for i, r := range rows {
		if r.ID != input[i].ID || !r.ReadRequired {
			t.Fatal(r)
		}
	}
	input[0].Retrieval.Method = "semantic"
	input[0].Summary = ""
	input[0].Title = "semantic"
	rows = packMemoryL2(input[:1], "数据库迁移", &core.Task{}, memoryPacking{})
	if rows[0].Representation != "card" || rows[0].Snippet != "" || rows[0].Summary != "前文。" || rows[0].SummarySource != "content_excerpt" {
		t.Fatal(rows)
	}
}

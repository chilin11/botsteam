package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

// Offline retrieval evaluation: realistic BotsTeam memories and queries,
// including queries that must return nothing. It reports precision@3 /
// recall@3 and fails if retrieval quality drops below the recorded floor, so
// ranking or tokenizer changes (or a future semantic lane) are measured, not
// guessed. Extend testdata/memory_eval.json with real misses when found.
func TestMemoryRetrievalEvaluation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "memory_eval.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Memories []struct {
			Key, Title, Content string
			Aliases             []string
		}
		Queries []struct {
			Query  string
			Expect []string
		}
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	s, _ := memoryStore(t)
	ctx := context.Background()
	const project = "proj_botsteam"
	task := memoryTask(t, s, "task_eval", project, "bot_frontend")
	keys := map[string]string{}
	for _, m := range set.Memories {
		saved := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Title: m.Title, Content: m.Content, Aliases: m.Aliases, Verification: core.VerificationValidated})
		keys[saved.ID] = m.Key
	}
	const k = 3
	var returned, relevant, expected, falseOnNegative int
	for _, q := range set.Queries {
		got, err := s.SearchTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, q.Query, k)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{}
		for _, key := range q.Expect {
			want[key] = true
		}
		hits := 0
		names := []string{}
		for _, m := range got {
			names = append(names, keys[m.ID])
			if want[keys[m.ID]] {
				hits++
			}
		}
		returned += len(got)
		relevant += hits
		expected += len(q.Expect)
		if len(q.Expect) == 0 && len(got) > 0 {
			falseOnNegative++
		}
		if hits < len(q.Expect) || len(q.Expect) == 0 && len(got) > 0 {
			t.Logf("miss %q: want %v, got %v", q.Query, q.Expect, names)
		}
	}
	precision, recall := 1.0, 1.0
	if returned > 0 {
		precision = float64(relevant) / float64(returned)
	}
	if expected > 0 {
		recall = float64(relevant) / float64(expected)
	}
	t.Logf("memory eval: %d queries, precision@%d=%.2f recall@%d=%.2f negatives-with-results=%d", len(set.Queries), k, precision, k, recall, falseOnNegative)
	// Floors recorded when this set was created; raise them as retrieval improves.
	if precision < 0.85 || recall < 0.9 || falseOnNegative > 0 {
		t.Fatalf("retrieval quality regressed: precision=%.2f recall=%.2f negatives=%d", precision, recall, falseOnNegative)
	}
}

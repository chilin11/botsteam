package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
)

func TestStructuredDeliveryFacts(t *testing.T) {
	now := time.Now()
	h := &core.HandoffContract{Headline: "已实现，但检查失败🙂", Revision: 1, CreatedAt: now, TestEvidence: "go test: failed", UnresolvedIssues: "blocked on external approval"}
	row := core.Task{ID: "review", Status: core.TaskCompleted, Kind: core.TaskKindReview, Handoff: h, UpdatedAt: now, ResultSummary: "CHANGES_REQUESTED\n" + strings.Repeat("<中文🙂>&", 1200)}
	for i := range 15 {
		h.ChangedFiles = append(h.ChangedFiles, fmt.Sprintf("src/module/%d.go", i))
	}
	out, _, _ := packStructuredDeliveries([]core.Task{row}, []childState{{Applicability: "stale"}}, nil)
	d := out[0]
	if d.Headline != h.Headline || d.Evidence != h.TestEvidence || d.Blockers != h.UnresolvedIssues || d.Applicability != "stale" || d.Verdict != "CHANGES_REQUESTED" || !d.Reverify || !slices.Equal(d.ChangedFiles, h.ChangedFiles) || deliverySize(d) > 2048 || !utf8.ValidString(d.Summary) {
		t.Fatal(d)
	}
	h.ChangedFiles = nil
	for i := range 64 {
		h.ChangedFiles = append(h.ChangedFiles, fmt.Sprintf("src/%d/%s.go", i, strings.Repeat("字", 150)))
	}
	rows := []core.Task{row}
	for i := range 14 {
		rows = append(rows, core.Task{ID: fmt.Sprintf("ok_%d", i), Status: core.TaskCompleted, ResultSummary: row.ResultSummary, Handoff: &core.HandoffContract{Revision: 1, CreatedAt: now, ChangedFiles: h.ChangedFiles}})
	}
	out, omitted, next := packStructuredDeliveries(rows, nil, nil)
	raw, _ := json.Marshal(out)
	if len(raw) > 12*1024 || len(out) > 9 || len(omitted)+len(out) != len(rows) || out[0].TaskID != "review" || !out[0].Reverify {
		t.Fatal(len(raw), len(out), omitted)
	}
	for _, d := range out {
		if deliverySize(d) > 2048 || d.ChangedFilesTotal != 64 || !slices.Contains(d.Trimmed, "changed_files") || !d.Truncated || len(d.ChangedFiles) == 0 || next[d.TaskID] == "" {
			t.Fatal(d)
		}
		for _, path := range d.ChangedFiles {
			if !slices.Contains(h.ChangedFiles, path) {
				t.Fatal("partial path")
			}
		}
	}
	for _, id := range omitted {
		if next[id] != "" {
			t.Fatal("cursor advanced without delivery")
		}
	}
	more, _, _ := packStructuredDeliveries(rows, nil, next)
	for _, d := range more {
		if next[d.TaskID] != "" {
			t.Fatal("replayed")
		}
	}
	rows = append(rows, core.Task{ID: "approved", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "APPROVE", UpdatedAt: now.Add(time.Minute)})
	out, _, _ = packStructuredDeliveries(rows, nil, nil)
	for _, d := range out {
		if d.Reverify {
			t.Fatal("later explicit approval ignored")
		}
	}
}

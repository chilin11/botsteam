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

func TestDeliveryBatchSharesSpaceAndKeepsVerificationTail(t *testing.T) {
	var rows []core.Task
	for i := range maxResumeDeliveries {
		id := fmt.Sprintf("work-%d", i)
		rows = append(rows, core.Task{ID: id, Status: core.TaskCompleted,
			ResultSummary: id + " 已实现\n" + strings.Repeat("多语言🙂<&>", 300) + "\n检查失败：" + id,
			Handoff:       &core.HandoffContract{Revision: 1, TestEvidence: "not independently checked", ChangedFiles: []string{id + ".go"}}})
	}
	ordinary, missing := readyDeliveries(rows)
	planned, omitted, _ := packStructuredDeliveries(rows, nil, nil)
	for _, batch := range [][]childDelivery{ordinary, planned} {
		raw, _ := json.Marshal(batch)
		if len(batch) != len(rows) || len(raw) > 12*1024 {
			t.Fatal(len(batch), len(raw), missing, omitted)
		}
		for _, d := range batch {
			if !strings.HasPrefix(d.Summary, d.TaskID+" 已实现") || !strings.HasSuffix(d.Summary, "检查失败："+d.TaskID) || !d.Truncated || !utf8.ValidString(d.Summary) || deliverySize(d) > 2048 || d.Evidence == "" || !slices.Contains(d.ChangedFiles, d.TaskID+".go") {
				t.Fatal(d)
			}
		}
	}
}

func TestDeliveryPreservesActualTailAfterSettlement(t *testing.T) {
	e, db, parent, _ := planFixture(t)
	ctx := t.Context()
	const limit = "验收未通过：请勿发布"
	text := "完成了本地修改。\n" + strings.Repeat("详细记录🙂\n", 1200) + limit
	child := &core.Task{ID: "long-report", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "local fix"}
	if err := db.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	observed := newObservedChanges("")
	if _, _, err := e.persistAttemptOutcome(ctx, child, attemptOutcome{employeeID: child.AssignedEmployeeID, observed: observed, finalText: text}); err != nil {
		t.Fatal(err)
	}
	for _, planned := range []bool{false, true} {
		resume := e.resumeWithReads
		if planned {
			resume = e.structuredResume
		}
		prompt, cursor, err := resume(ctx, parent, nil, "")
		if err != nil || cursor[child.ID] == "" || !strings.Contains(prompt, limit) || !strings.Contains(prompt, `"truncated":true`) {
			t.Errorf("planned=%v: lost final limitation after persistence: %v", planned, err)
		}
	}
	reply, err := db.GetTaskFinalReply(ctx, child.ID)
	if err != nil || reply == nil || reply.Text != text {
		t.Fatal("full final reply changed", err)
	}
	remote, ok := decodeRemoteSettled(remoteSettledOutcome(child, child.AssignedEmployeeID, text, "", observed))
	if !ok || remote.Reply != text || !strings.Contains(remote.Summary, limit) || !strings.HasSuffix(remote.Summary, "\n[bounded]") {
		t.Error("SSH settlement lost the actual end of the member report")
	}
}

func TestDeliveryNeverInventsPartialPaths(t *testing.T) {
	files := []string{"src/" + strings.Repeat("長", 60) + ".go", "check.go"}
	for _, summary := range []string{"short", "start" + strings.Repeat("<>&", 800) + "failed check"} {
		out, _ := readyDeliveries([]core.Task{{ID: "delivery", Status: core.TaskCompleted, ResultSummary: summary, Handoff: &core.HandoffContract{ChangedFiles: files}}})
		if len(out) != 1 || !slices.Equal(out[0].ChangedFiles, files) || deliverySize(out[0]) > 2048 {
			t.Errorf("lost or fabricated a path for %d-byte summary: %+v", len(summary), out)
		}
	}
}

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

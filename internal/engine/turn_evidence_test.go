package engine

import (
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestTurnGateRequiresLaterSettledApproval(t *testing.T) {
	now := time.Now().UTC()
	gate := func(reply string, status core.TaskStatus, at time.Time) core.Task {
		return core.Task{Kind: core.TaskKindReview, ResultSummary: reply, Status: status, UpdatedAt: at}
	}
	tasks := []core.Task{
		{ID: "root", Handoff: &core.HandoffContract{TestEvidence: "Engine observed no successful write/edit tool calls."}},
		gate("APPROVE\nFirst check", core.TaskCompleted, now.Add(-time.Second)),
		gate("CHANGES_REQUESTED\nMore checks needed", core.TaskCompleted, now),
		gate("APPROVE", core.TaskFailed, now.Add(time.Second)),
		gate(reviewSkippedPrefix+" Empty review", core.TaskCompleted, now.Add(2*time.Second)),
		{ID: "fix", Status: core.TaskCompleted, ResultSummary: "APPROVE", Handoff: &core.HandoffContract{TestEvidence: "All checks passed"}},
	}
	got := BuildTurnEvidence(tasks, nil, nil, false)
	if !got.NeedsReverify || len(got.ReviewGates) != 4 || got.ReviewGates[2].Verdict != "unknown" || got.ReviewGates[3].Verdict != "skipped" || len(got.SelfReported) != 1 || got.SelfReported[0].Source != "self_reported" || len(got.ObservedCommands) != 0 {
		t.Fatalf("unexpected evidence: %+v", got)
	}
}

func TestReviewLegacyApprovalNeedsAnUnambiguousPair(t *testing.T) {
	now := time.Now().UTC()
	rows := []core.Task{
		{ID: "root"},
		{ID: "reject", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "CHANGES_REQUESTED"},
		{ID: "ok", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "APPROVE", UpdatedAt: now},
	}
	if !BuildTurnEvidence(rows, nil, nil, false).NeedsReverify {
		t.Fatal("missing time cannot establish a later approval")
	}
	rows[1].UpdatedAt = now.Add(-time.Second)
	if BuildTurnEvidence(rows, nil, nil, false).NeedsReverify {
		t.Fatal("legacy pair ignored")
	}
	rows = append(rows, core.Task{ID: "another", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "APPROVE", UpdatedAt: now.Add(time.Second)})
	if !BuildTurnEvidence(rows, nil, nil, false).NeedsReverify {
		t.Fatal("ambiguous legacy reviews cleared a finding without a link")
	}
}

func TestReviewRecheckRequiresTheCitedFinding(t *testing.T) {
	now := time.Now().UTC()
	gate := func(id, result, dep string, at time.Time) core.Task {
		return core.Task{ID: id, ParentID: "root", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: result, DependencyTaskIDs: []string{dep}, UpdatedAt: at}
	}
	rejected := gate("r1", "CHANGES_REQUESTED\nMissing error path", "work", now)
	fix := core.Task{ID: "fix", ParentID: "root", Status: core.TaskCompleted, DependencyTaskIDs: []string{"work", "r1"}}
	approval := gate("r2", "APPROVE", "fix", now.Add(time.Second))
	for _, tc := range []struct {
		name string
		edit func(*core.Task, *core.Task)
		want bool
	}{
		{"linked", func(_, _ *core.Task) {}, false},
		{"confirmed sequence", func(f, _ *core.Task) { f.UpdatedAt = now.Add(time.Millisecond) }, false},
		{"fix before rejection", func(f, _ *core.Task) { f.UpdatedAt = now.Add(-time.Second) }, true},
		{"fix after approval", func(f, _ *core.Task) { f.UpdatedAt = now.Add(2 * time.Second) }, true},
		{"fix same time as approval", func(f, a *core.Task) { f.UpdatedAt = a.UpdatedAt }, true},
		{"direct", func(_, a *core.Task) { a.DependencyTaskIDs = []string{"r1"} }, false},
		{"shared input", func(f, _ *core.Task) { f.DependencyTaskIDs = []string{"work"} }, true},
		{"no scope", func(_, a *core.Task) { a.DependencyTaskIDs = nil }, true},
		{"missing input", func(_, a *core.Task) { a.DependencyTaskIDs = []string{"missing"} }, true},
		{"foreign fix", func(f, _ *core.Task) { f.ParentID = "other" }, true},
		{"failed fix", func(f, _ *core.Task) { f.Status = core.TaskFailed }, true},
		{"equal time", func(_, a *core.Task) { a.UpdatedAt = now }, true},
		{"earlier", func(_, a *core.Task) { a.UpdatedAt = now.Add(-time.Second) }, true},
		{"failed review", func(_, a *core.Task) { a.Status = core.TaskFailed }, true},
		{"not a verdict", func(_, a *core.Task) { a.ResultSummary = "NOT APPROVED" }, true},
		{"bold first line", func(_, a *core.Task) { a.ResultSummary = "**Approve**\r\nNo defects" }, false},
		{"partial markup", func(_, a *core.Task) { a.ResultSummary = "**APPROVE" }, true},
		{"trailing comment", func(_, a *core.Task) { a.ResultSummary = "APPROVE unless changed" }, true},
		{"skipped", func(_, a *core.Task) { a.ResultSummary = reviewSkippedPrefix }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, a := fix, approval
			tc.edit(&f, &a)
			rows := []core.Task{{ID: "root"}, a, f, rejected}
			if got := BuildTurnEvidence(rows, nil, nil, false); got.NeedsReverify != tc.want {
				t.Fatal(got.ReviewGates)
			}
			out, _, _ := packStructuredDeliveries(rows[1:], nil, nil)
			for _, d := range out {
				if d.TaskID == rejected.ID && d.Reverify == tc.want && (d.Blockers == "Missing error path") == tc.want {
					return
				}
			}
			t.Fatal(out)
		})
	}
}

func TestReviewFormattedFindingStillNeedsRecheck(t *testing.T) {
	rows := []core.Task{{ID: "root"}, {ID: "gate", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "**changes_requested**\r\nStill blocked"}}
	got := BuildTurnEvidence(rows, nil, nil, false)
	if !got.NeedsReverify || len(got.ReviewGates) != 1 || got.ReviewGates[0].Reason != "Still blocked" {
		t.Fatal(got.ReviewGates)
	}
}

func TestTurnCommandUnknownNeverBecomesSuccess(t *testing.T) {
	zero := 0
	events := []store.TurnToolEvent{
		{TaskID: "root", CommandEvent: store.CommandEvent{ID: 3, Tool: "bash", RunID: "r", RunStatus: "settled", Kind: "tool_execution_end", CallID: "cancelled", ExitCode: &zero, Unconfirmed: true}},
		{TaskID: "root", CommandEvent: store.CommandEvent{ID: 2, Tool: "bash", RunID: "r", RunStatus: "settled", Kind: "tool_execution_end", CallID: "job", ExitCode: &zero}},
		{TaskID: "root", CommandEvent: store.CommandEvent{ID: 1, Tool: "bash", RunID: "r", RunStatus: "settled", Kind: "tool_execution_start", CallID: "interrupted"}},
	}
	jobs := []store.CommandJob{{ID: "unknown", TaskID: "root", RunID: "r", ToolCallID: "job", State: "unknown"}, {ID: "no-event", TaskID: "root", RunID: "r", ToolCallID: "missing", State: "failed"}}
	got := BuildTurnEvidence([]core.Task{{ID: "root"}}, events, jobs, true)
	if len(got.ObservedCommands) != 4 || !got.Truncated {
		t.Fatal(got)
	}
	for _, cmd := range got.ObservedCommands {
		if cmd.Status != "unknown" || cmd.ExitCode != nil {
			t.Fatalf("unconfirmed command: %+v", cmd)
		}
	}
}

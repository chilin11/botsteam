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

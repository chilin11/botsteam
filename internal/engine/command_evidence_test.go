package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestCommandEvidenceFailureCancellationAndOrder(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "command-history", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Checks"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"failed-run", "cancelled-run"} {
		if err := s.CreateRun(ctx, &core.Run{ID: run, TaskID: child.ID, Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
	}
	record := func(run, kind, tool, id, cmd string, fields map[string]any) {
		t.Helper()
		raw := map[string]any{"type": kind, "toolName": tool, "toolCallId": id, "args": map[string]string{"command": cmd}}
		for k, v := range fields {
			raw[k] = v
		}
		b, _ := json.Marshal(raw)
		if _, err := s.RecordEvent(ctx, child.ID, run, kind, toolEventPayload(b)); err != nil {
			t.Fatal(err)
		}
	}
	const start, end = "tool_execution_start", "tool_execution_end"
	record("failed-run", start, "bash", "first", "go test ./...", nil)
	record("failed-run", end, "write", "w", "", nil)
	record("failed-run", end, "bash", "first", "", map[string]any{"result": map[string]any{"structuredContent": map[string]any{"exit_code": 2, "wall_time_seconds": 0.4}}})
	record("failed-run", start, "bash", "reused", "echo PRIVATE-value", nil) // missing end in this Run
	if err := s.FinishRun(ctx, "failed-run", core.RunFailed, 1, "provider failure"); err != nil {
		t.Fatal(err)
	}
	record("cancelled-run", start, "bash", "reused", "pytest -q", nil)
	record("cancelled-run", end, "bash", "reused", "", map[string]any{"outcomeUnconfirmed": true, "result": map[string]any{"structuredContent": map[string]int{"exit_code": 0}}})
	record("cancelled-run", start, "powershell", "other", "curl --header X:PRIVATE-key", nil)
	record("cancelled-run", end, "powershell", "other", "", map[string]any{"isError": true, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": "Command exited with code 0. PRIVATE-response"}}}})
	record("cancelled-run", end, "edit", "failed-write", "", map[string]any{"isError": true})
	if err := s.FinalizeTask(ctx, child.ID, "cancelled-run", core.TaskCancelled, core.RunAborted, "[WIP] all tests passed, exit 0", "cancelled", nil); err != nil {
		t.Fatal(err)
	}
	v, err := e.RuntimeTool(ctx, parent.ID, "task_result", json.RawMessage(`{"task_id":"command-history"}`))
	if err != nil {
		t.Fatal(err)
	}
	receipt := v.(map[string]any)["command_evidence"].(commandEvidence)
	if len(receipt.Commands) != 4 || receipt.Truncated || receipt.Freshness != "recheck_required" || receipt.WorkspaceVersion != "unknown" {
		t.Fatalf("%+v", receipt)
	}
	cs := receipt.Commands
	if c := cs[0]; c.ExitCode == nil || *c.ExitCode != 2 || c.WallSeconds == nil || *c.WallSeconds != 0.4 || c.RunStatus != "failed" || c.WriteOrder != "write_completed_while_command_open" {
		t.Fatalf("first receipt %+v", c)
	}
	if cs[1].End != 0 || cs[1].Outcome != "unconfirmed" || cs[2].RunStatus != "aborted" || cs[2].ExitCode != nil || cs[2].Outcome != "unconfirmed" || cs[3].Outcome != "tool_error" || cs[3].ExitCode != nil || cs[3].WallSeconds != nil {
		t.Fatalf("mixed attempts or invented outcomes: %+v", cs)
	}
	b, _ := json.Marshal(receipt)
	if strings.Contains(string(b), "PRIVATE") || strings.Contains(string(b), "all tests passed") {
		t.Fatal(string(b))
	}
}

func TestChecklistWarningsDoNotMergeRedactedCommandsOrOverlappingChecks(t *testing.T) {
	zero, bad := 0, 1
	first := commandReceipt{RunID: "run", Start: 1, End: 4, Command: "npm test", Outcome: "exited", ExitCode: &bad}
	second := commandReceipt{RunID: "run", Start: 5, End: 6, Command: "npm test", check: true, Outcome: "exited", ExitCode: &zero}
	check := func(n int) {
		t.Helper()
		if got := (commandEvidence{Commands: []commandReceipt{first, second}}).warnings(); len(got) != n {
			t.Fatal(got, first, second)
		}
	}
	check(0)
	first.tool, second.tool = "bash", "powershell"
	check(1)
	second.tool = first.tool
	first.Outcome, first.ExitCode = "unconfirmed", nil
	check(1)
	first.Outcome, first.ExitCode = "exited", &bad
	second.RunID = "different"
	check(1)
	second.RunID, second.Start = "run", 3
	check(1)
	second.Start, second.WriteOrder = 5, "write_completed_while_command_open"
	check(2)
	second.WriteOrder = ""
	first.Command, second.Command = evidenceCommand("npm run private-one", false), evidenceCommand("npm run private-two", false)
	check(1)
}

func TestChecklistStaleHintOnlyForChecks(t *testing.T) {
	for cmd, want := range map[string]bool{
		"pwd": false, "git status": false, "echo npm test": false, "git diff --check": false,
		"npm run check": true, "go test -race ./internal/engine": true, "node --test scripts/demo.test.cjs": true,
		"./gradlew --offline :app:assembleDebug": true, "./gradlew tasks": false,
	} {
		if got := checkInvocation.MatchString(cmd); got != want {
			t.Errorf("%q: check=%v", cmd, got)
		}
	}
}

func TestObservedShellKeepsMixedOutcomesInBoundedDelivery(t *testing.T) {
	o := newObservedChanges("")
	for _, event := range []string{`{"toolName":"bash","exitCode":1}`, `{"toolName":"bash","outcomeUnconfirmed":true}`, `{"toolName":"powershell","exitCode":0}`} {
		o.record("tool_execution_end", []byte(event))
	}
	rows, _ := readyDeliveries([]core.Task{{ID: "work", Status: core.TaskCompleted, Handoff: &core.HandoffContract{TestEvidence: o.evidence()}}})
	if !strings.Contains(rows[0].Evidence, "failed or were blocked") || !strings.Contains(rows[0].Evidence, "lacked confirmed exits") || !strings.Contains(o.evidence(), shellUntrackedMarker) {
		t.Fatal(rows)
	}
}

func TestCommandEvidenceOmitsSensitiveAndLongArguments(t *testing.T) {
	for _, cmd := range []string{"curl https://user:PRIVATE@host/a", "PRIVATE=abc go test ./...", "echo PRIVATE", "go test ./...\nprintf PRIVATE", "go test -args --password PRIVATE", "bash -c 'echo PRIVATE'", "go test ./" + strings.Repeat("PRIVATE", 500)} {
		if got := evidenceCommand(cmd, false); strings.Contains(got, "PRIVATE") || len(got) > 64 {
			t.Fatal(got)
		}
	}
	if got := evidenceCommand("go test ./...", true); got == "go test ./..." {
		t.Fatal("prefix presented as complete command")
	}
	for _, cmd := range []string{"go test -race ./...", "npm run lint", "pytest -q"} {
		if evidenceCommand(cmd, false) != cmd {
			t.Fatal(cmd)
		}
	}
}

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestSteerFollowupLateAndUnconfirmed(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	for _, id := range []string{"front", "api", "qa", "gate"} {
		row := &core.Task{ID: id, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", ProjectID: root.ProjectID, ParentID: root.ID}
		switch id {
		case "qa":
			row.DependencyTaskIDs = []string{"front"}
		case "gate":
			row.DependencyTaskIDs = []string{"qa"}
		}
		if err := s.CreateTask(ctx, row); err != nil {
			t.Fatal(err)
		}
		if id == "api" {
			continue
		}
		h := BuildHandoff(id, row.AssignedEmployeeID, "", "old result", "", []string{id + "/index.ts"}, "check", "", 1)
		if err := s.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, h.Summary, "", h); err != nil {
			t.Fatal(err)
		}
	}
	const text = "只修改 `front/index.ts`，其他页面不动。"
	if _, err := s.QueueSteerFanout(ctx, "steer_root", root.ID, "old", text, []store.SteerRecipient{{ID: "steer_api", TaskID: "api", EmployeeID: "bot_frontend"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishSteers(ctx, "api", "", false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, "api", "", core.TaskCompleted, core.RunSettled, "[steer_api applied] unconfirmed claim", "", nil); err != nil {
		t.Fatal(err)
	}
	prompt, err := e.appendQueuedSteers(ctx, root.ID, "resume", "prior")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{text, `"transport":"failed"`, `"path_matches":["front"]`, `"possible_downstream":["qa","gate"]`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("missing %s in %s", want, prompt)
		}
	}
	if strings.Contains(prompt, "member_report") || strings.Contains(prompt, "unconfirmed claim") {
		t.Fatal("unconfirmed transport credited")
	}
	if other, err := s.ClaimedSteerCopies(ctx, root.ID, "other"); err != nil || len(other) != 0 {
		t.Fatal("cross-run leak", other, err)
	}
	if next, err := e.appendQueuedSteers(ctx, root.ID, "resume", "unchanged"); err != nil || next != "unchanged" {
		t.Fatal("empty batch must add no overhead", next, err)
	}
	t.Logf("one correction, four children: %d additional bytes after the original batch JSON", len(prompt)-strings.Index(prompt, "\n\nAccount for"))
}

func TestSteerMemberReportConservative(t *testing.T) {
	parse := func(text string) steerReceiptNote {
		notes := map[string]steerReceiptNote{}
		store.CollectSteerReports(store.TaskFinalReply{Text: text, RunID: "run"}, map[string]string{"steer_child": "run"}, notes)
		return notes["steer_child"]
	}
	for _, text := range []string{"", "[steer_root applied] wrong id", "[steer_child applied]", "[steer_child verified] no", "[steer_child applied] a\n[steer_child pending] b", "```text\n[steer_child applied] sample\n```", "[steer_child applied] a\n" + strings.Repeat("x", 9000) + "\n[steer_child pending] b"} {
		if parse(text).Report != "" {
			t.Fatal("untrusted report credited", text)
		}
	}
	for _, kind := range []string{"applied", "pending", "unaffected", "superseded"} {
		note := parse("headline\n[steer_child " + kind + "] detail")
		if note.Report != kind || note.Reason != "detail" {
			t.Fatal(note)
		}
	}
}

func TestSteerReportRequiresMatchingFinalRun(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	row := core.Task{ID: "worker", Title: "long reply", ParentID: root.ID, ProjectID: root.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, &row); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", 9000) + "\n[steer_1 applied] first\n[steer_2 pending] second\n[steer_3 applied] older run"
	row.Status = core.TaskCompleted
	row.ResultSummary = store.BoundText(text, 8192)
	if err := s.FinalizeTaskWithReply(ctx, row.ID, "new", row.Status, core.RunSettled, row.ResultSummary, "", nil, text); err != nil {
		t.Fatal(err)
	}
	copies := []store.SteerCopy{{TaskID: row.ID, CopyID: "steer_1", RunID: "new", Status: "delivered"}, {TaskID: row.ID, CopyID: "steer_2", RunID: "new", Status: "delivered"}, {TaskID: row.ID, CopyID: "steer_3", RunID: "old", Status: "delivered"}}
	get := func() map[string]steerReceiptNote { return e.steerReports(ctx, []core.Task{row}, copies) }
	if notes := get(); notes["steer_1"].Report != "applied" || notes["steer_2"].Report != "pending" || notes["steer_3"].Report != "" {
		t.Fatal(notes)
	}
	row.Control = &core.TaskControl{UserInterrupted: true}
	if get()["steer_1"].Report != "" {
		t.Fatal("stopped task credited")
	}
	row.Control, row.Status = nil, core.TaskFailed
	if get()["steer_1"].Report != "" {
		t.Fatal("failed task credited")
	}
}

func TestSteerPiColdRestoreWithoutReplay(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	p, err := s.GetProject(ctx, root.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	emp, err := s.GetEmployee(ctx, root.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	const decision = "KEEP_EXISTING_API"
	if _, err = s.QueueSteer(ctx, "steer_prior", root.ID, "old", decision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimSteer(ctx, root.ID, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeliverSteer(ctx, root.ID, "old", "steer_prior", decision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_new", root.ID, "next", "NEW_INPUT"); err != nil {
		t.Fatal(err)
	}
	for _, plan := range []sessionPlan{{kind: sessionFresh}, {kind: sessionDelegated}} {
		prep, err := e.prepareAttemptPrompt(ctx, "", root, p, emp, p.RootPath, plan, true, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(prep.prompt.full, decision) != (plan.kind == sessionFresh) || strings.Contains(prep.prompt.full, "NEW_INPUT") || strings.Contains(prep.prompt.system, decision) {
			t.Fatal("bad restore or cache prefix")
		}
		if plan.kind == sessionFresh {
			full, err := e.appendQueuedSteers(ctx, root.ID, "next", prep.prompt.full)
			if err != nil || strings.Count(full, decision) != 1 || strings.Count(full, "NEW_INPUT") != 1 || strings.Index(full, decision) > strings.Index(full, "NEW_INPUT") {
				t.Fatal("restored correction lost or replayed", err)
			}
		}
	}
	if m, err := s.GetSteer(ctx, "steer_prior"); err != nil || m.RunID != "old" || m.Status != "delivered" {
		t.Fatal("prior correction requeued", m, err)
	}
}

func TestSteerLargeBatchKeepsEveryCorrection(t *testing.T) {
	var hints []steerImpact
	for i := 0; i < 20; i++ {
		h := steerImpact{ID: fmt.Sprintf("steer_%032d", i)}
		for j := 0; j < 32; j++ {
			n := steerReceiptNote{TaskID: fmt.Sprintf("task_%032d", j), Transport: "delivered", Report: "pending", Reason: strings.Repeat("x", 180)}
			if j == 0 {
				n.Report = ""
			}
			h.Copies = append(h.Copies, n)
		}
		hints = append(hints, h)
	}
	text := formatSteerImpacts(hints)
	if len(text) > 6<<10 || strings.Count(text, `"unknown":1,"pending":31`) != 20 {
		t.Fatal(text)
	}
	for _, h := range hints {
		if strings.Count(text, h.ID) != 1 {
			t.Fatal("missing or repeated correction", h.ID)
		}
	}
}

func TestSteerMixedLanguageScope(t *testing.T) {
	paths := map[string][]string{"ui": {"src/ui"}, "api": {"api/handler.go"}, "docs": {"文档/指南.md"}}
	rows := []core.Task{{ID: "ui"}, {ID: "api"}, {ID: "docs"}}
	for _, input := range []string{`只改src/ui/button.ts颜色`, `修改 .\src\ui\button.ts:12`, "`src/ui/button.ts`"} {
		if got := mentionedScope(input, paths, rows); len(got) != 1 || got[0] != "ui" {
			t.Fatal(input, got)
		}
	}
	if got := mentionedScope("查看 `文档/指南.md`，另有 src/ui2/item.ts", paths, rows); len(got) != 1 || got[0] != "docs" {
		t.Fatal(got)
	}
}

func TestSteerLiveWireRejectsChangedText(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	if _, err := s.QueueSteer(ctx, "steer_live", root.ID, "run", "original"); err != nil {
		t.Fatal(err)
	}
	m, err := s.ClaimSteer(ctx, root.ID, "run")
	if err != nil || m == nil {
		t.Fatal(err)
	}
	if liveSteerWire(m) != "[BotsTeam steer steer_live]\noriginal" {
		t.Fatal("root wire changed")
	}
	m.Recipient = true
	wire := liveSteerWire(m)
	for _, wrong := range []string{strings.Replace(wire, "original", "altered", 1), wire + " stray", strings.TrimSuffix(wire, memberSteerReminder(m.ID))} {
		raw, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": wrong}}}})
		if err := e.observeSteer(root.ID, "run", raw); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.GetSteer(ctx, m.ID); err != nil || got.Status != "sent" {
		t.Fatal("inexact confirmation", got, err)
	}
}

func TestIncrementalRecheckOnlyAffectedEvidence(t *testing.T) {
	var rows []core.Task
	for i, id := range []string{"front", "api", "qa", "fix"} {
		row := core.Task{ID: id, Status: core.TaskCompleted, Handoff: &core.HandoffContract{CreatedAt: time.Unix(int64(i), 0), ChangedFiles: []string{id + ".go"}}}
		if id == "qa" {
			row.DependencyTaskIDs = []string{"front"}
		}
		if id == "fix" {
			row.DependencyTaskIDs = []string{"front"}
			row.Handoff.ChangedFiles = []string{"front.go"}
		}
		rows = append(rows, row)
	}
	_, _, cursor := readyDeliveriesSince(rows[:3], nil)
	fresh, _, next := readyDeliveriesSince(rows, cursor)
	if len(fresh) != 1 || fresh[0].TaskID != "fix" {
		t.Fatal("old bodies resent", fresh)
	}
	states := resumedChildStates(rows, cursor, next)
	for i, want := range []string{"check_changed_scope_before_reuse", "reuse_if_still_applicable", "check_changed_scope_before_reuse", ""} {
		if states[i].PriorDelivery != want {
			t.Fatal(states[i])
		}
	}
	if resumedChildStates(rows, next, next)[3].PriorDelivery != "reuse_if_still_applicable" {
		t.Fatal("fresh fix inherited a stale warning")
	}
	cold := resumedChildStates(rows, nil, next)
	if cold[0].PriorDelivery != "check_changed_scope_before_reuse" || cold[2].PriorDelivery != "check_changed_scope_before_reuse" || cold[1].PriorDelivery != "" {
		t.Fatal("cold stale checks", cold)
	}
	rows[2].Kind, rows[2].ResultSummary = core.TaskKindReview, "CHANGES_REQUESTED\nFix the layout"
	_, _, beforeFix := readyDeliveriesSince(rows[:3], nil)
	if resumedChildStates(rows[:3], beforeFix, beforeFix)[2].PriorDelivery != "" {
		t.Fatal("rejected review suggested for reuse")
	}
	rows[1].Control = &core.TaskControl{DispatchPaused: true}
	if resumedChildStates(rows, cursor, next)[1].PriorDelivery != "" {
		t.Fatal("paused work marked reusable")
	}
}

func TestSingleDispatchPreservesDistinctContracts(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	var ids = map[string]bool{}
	for _, tc := range []struct {
		readOnly bool
		handoff  *core.HandoffContract
	}{
		{false, nil}, {true, nil}, {false, &core.HandoffContract{SourceTaskID: "upstream", Revision: 1, Summary: "first"}}, {false, &core.HandoffContract{SourceTaskID: "upstream", Revision: 2, Summary: "revised"}},
	} {
		task, err := e.delegateSubtaskMode(ctx, root.ID, "bot_frontend", "same", "brief", tc.handoff, nil, tc.readOnly)
		if err != nil || ids[task.ID] {
			t.Fatal("distinct request collapsed", task, err)
		}
		ids[task.ID] = true
		dup, err := e.delegateSubtaskMode(ctx, root.ID, "bot_frontend", "same", "brief", tc.handoff, nil, tc.readOnly)
		if err != nil || dup.ID != task.ID {
			t.Fatal("identical request duplicated", dup, err)
		}
	}
	if rows, err := s.ListSubtasks(ctx, root.ID); err != nil || len(rows) != len(ids) {
		t.Fatal(len(rows), err)
	}
}

func TestNoRepeatedLiveDispatch(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	first, err := e.DelegateSubtask(ctx, root.ID, "bot_frontend", "title", "brief", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.DelegateSubtask(ctx, root.ID, "bot_frontend", "title", "brief", nil, []string{}...)
	if err != nil || first.ID != second.ID {
		t.Fatal("live duplicate single", second, err)
	}
	plan := samplePlan()
	if _, err := e.DelegatePlan(ctx, root.ID, plan); err != nil {
		t.Fatal(err)
	}
	plan.ID = "repeated"
	if _, err := e.DelegatePlan(ctx, root.ID, plan); err == nil || !strings.Contains(err.Error(), "still active") {
		t.Fatal("duplicate batch", err)
	}
	repeat := plan.Tasks[1]
	repeat.Key = "page2"
	plan.Tasks = append(plan.Tasks, repeat)
	if _, err := e.DelegatePlan(ctx, root.ID, plan); err == nil || !strings.Contains(err.Error(), "duplicate the same") {
		t.Fatal("duplicate step", err)
	}
	if children, err := s.ListSubtasks(ctx, root.ID); err != nil || len(children) != 3 {
		t.Fatal("extra children", len(children), err)
	}
	plan.Tasks[2].Acceptance = "A separate accessibility check"
	plan.Tasks = plan.Tasks[2:]
	if _, err := e.DelegatePlan(ctx, root.ID, plan); err != nil {
		t.Fatal("distinct acceptance blocked", err)
	}
}

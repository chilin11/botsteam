package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/safefile"
)

func TestPreparedPlanViewIsStableAndInvalidReceiptsFailClosed(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	task := &core.Task{ID: "member", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "work", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	raw := `{"plan_id":"one","shared_context":"shared decision","tasks":[{"task_id":"member","owned_paths":["./src/ui"],"assessment":{"work_class":"standard","selection_reason":"UI"},"member_level":"senior"}]}`
	if _, err := s.RecordEvent(ctx, parent.ID, "", "team_plan", raw); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(ctx, parent.ProjectID)
	emp, _ := s.GetEmployee(ctx, task.AssignedEmployeeID)
	prompt, _, _, err := e.assemble(ctx, task, p, emp, p.RootPath)
	if err != nil || prompt.assignment == nil || prompt.assignment.Level != "senior" || prompt.assignment.Assessment.Reason != "UI" || prompt.batchSharedContext != "shared decision" || strings.Join(prompt.ownedPaths, ",") != "src/ui" {
		t.Fatal(err, prompt.assignment, prompt.ownedPaths)
	}
	frozen := context.WithValue(ctx, preparedScopeKey{}, preparedScope{task.ID, parent.ID, prompt.ownedPaths})
	if _, err := s.RecordEvent(ctx, parent.ID, "", "team_plan", `{"tasks":`); err != nil {
		t.Fatal(err)
	}
	got := e.TaskOwnedPaths(frozen, task)
	got[0] = "other"
	if scopes := e.TaskOwnedPaths(frozen, task); len(scopes) != 1 || scopes[0] != "src/ui" {
		t.Fatal(scopes)
	}
	if scopes := e.TaskOwnedPaths(ctx, task); len(scopes) != 1 || scopes[0] != "." {
		t.Fatal("lost protection", scopes)
	}
	if _, _, _, err := e.assemble(ctx, task, p, emp, p.RootPath); err == nil {
		t.Fatal("bad plan started unrestricted member")
	}
}

func TestPiConfirmedResumeUsesDeltaAndColdRecovery(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	p, _ := s.GetProject(ctx, parent.ProjectID)
	emp, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	dir, err := safefile.CreatePrivateDir(t.TempDir(), "history")
	if err != nil {
		t.Fatal(err)
	}
	plan := sessionPlan{kind: sessionDelegated, id: "session", dir: dir, file: filepath.Join(dir, "test_session.jsonl"), marker: sessionMarker{TaskID: parent.ID, SessionID: "session", TeamSHA: "saved-team", RulesSHA: "saved-rules"}}
	header, _ := json.Marshal(map[string]string{"type": "session", "id": plan.id, "cwd": p.RootPath})
	if err := os.WriteFile(plan.file, append(header, []byte("\n{\"type\":\"message\",\"message\":{\"role\":\"user\",\"content\":\"current turn\"}}\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	initial := plan
	initial.kind = sessionFresh
	plan.marker.PiWitness = initial.witnessAccepted(parent.ID, piAcceptedInput{Digest: piDigest("current turn")})
	plan.confirmPiResume(parent.ID)
	if plan.kind != sessionDelegated {
		t.Fatal("lost confirmed history")
	}
	prep, err := e.prepareAttemptPrompt(ctx, "", parent, p, emp, p.RootPath, plan, true, false, false)
	if err != nil || prep.prompt.full != "" || prep.prompt.system == "" || prep.teamSHA != "saved-team" || prep.rulesSHA != "saved-rules" || prep.prompt.teamLoaded {
		t.Fatalf("unexpected resume: %v %+v", err, prep)
	}
	child := &core.Task{ID: "member", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "implement", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	h := BuildHandoff(child.ID, child.AssignedEmployeeID, "", "delivery", "", nil, "report-one", "", 1)
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskCompleted, core.RunSettled, "delivery-one", "", h); err != nil {
		t.Fatal(err)
	}
	first, cursor, err := e.resumePromptSince(ctx, parent, nil)
	if err != nil || !strings.Contains(first, "delivery-one") {
		t.Fatal(first, err)
	}
	rows, err := s.ResumeChildren(ctx, parent.ID, cursor)
	if err != nil || len(rows) != 1 || rows[0].ResultSummary != "" || rows[0].Handoff.TestEvidence != "" {
		t.Fatal("loaded acknowledged body", err, rows)
	}
	next, _, err := e.resumePromptSince(ctx, parent, cursor)
	if err != nil || strings.Contains(next, "delivery-one") || !strings.Contains(next, "delegated_task_statuses") {
		t.Fatal(next, err)
	}
	h.TestEvidence = "report-two"
	if err := s.SaveHandoff(ctx, h); err != nil {
		t.Fatal(err)
	}
	updated, _, err := e.resumePromptSince(ctx, parent, cursor)
	if err != nil || !strings.Contains(updated, "report-two") {
		t.Fatal(updated, err)
	}
	if err := os.Remove(plan.file); err != nil {
		t.Fatal(err)
	}
	plan.confirmPiResume(parent.ID)
	cold, err := e.prepareAttemptPrompt(ctx, "", parent, p, emp, p.RootPath, plan, true, false, false)
	if err != nil || plan.kind != sessionFresh || plan.file != "" || !strings.Contains(cold.prompt.full, "delivery-one") || !strings.Contains(cold.prompt.full, parent.Title) {
		t.Fatal("cold resume lost task", err)
	}
}

func TestResumeCompactsOnlyConfirmedUnchangedDeliveries(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	for i := range 8 {
		id := fmt.Sprintf("task_delivery_%02d", i)
		child := &core.Task{ID: id, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "核对接口返回与错误边界：" + id, Mode: core.ModeDirect}
		if err := s.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
		h := outputHandoff(id, child.AssignedEmployeeID, "done")
		if err := s.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, "done", "", h); err != nil {
			t.Fatal(err)
		}
	}
	for _, resume := range []func(context.Context, *core.Task, map[string]string, string) (string, map[string]string, error){e.resumeWithReads, e.structuredResume} {
		first, cursor, err := resume(ctx, parent, nil, "")
		if err != nil || len(cursor) != 8 || strings.Count(first, "核对接口") != 8 {
			t.Fatal(first, err)
		}
		warm, next, err := resume(ctx, parent, cursor, "")
		_, raw, ok := strings.Cut(warm, "Delegation update (JSON):\n")
		var packet struct {
			Statuses []childState `json:"delegated_task_statuses"`
		}
		if err != nil || !ok || json.Unmarshal([]byte(raw), &packet) != nil || len(packet.Statuses) != 8 || strings.Contains(raw, "ready_child_deliveries") {
			t.Fatal(warm, err)
		}
		compact, _ := json.Marshal(packet.Statuses)
		for i, st := range packet.Statuses {
			if st.Title != "" || st.Control != nil || st.EmployeeID != "bot_frontend" || st.Status != core.TaskCompleted || st.PriorDelivery != "reuse_if_still_applicable" || next[st.TaskID] == "" || next[st.TaskID] != cursor[st.TaskID] {
				t.Fatal(st)
			}
			packet.Statuses[i].Title = "核对接口返回与错误边界：" + st.TaskID
			packet.Statuses[i].Control = &core.TaskControl{TaskID: st.TaskID}
		}
		previous, _ := json.Marshal(packet.Statuses)
		t.Logf("8 confirmed task statuses: %d -> %d JSON bytes", len(previous), len(compact))
		delete(cursor, "task_delivery_02")
		mixed, _, err := resume(ctx, parent, cursor, "")
		if err != nil || strings.Count(mixed, "核对接口") != 1 || !strings.Contains(mixed, "核对接口返回与错误边界：task_delivery_02") {
			t.Fatal(mixed, err)
		}
	}
}

func TestObservedFileVersionsInvalidateSuccessorsWithoutRewritingHistory(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	p, _ := s.GetProject(ctx, parent.ProjectID)
	body := []byte("one\r\ntwo\n")
	path := filepath.Join(p.RootPath, "file.go")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	o := newObservedChanges(p.RootPath)
	o.record("tool_execution_start", toolEvent("tool_execution_start", "edit", "edit1", "file.go", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "edit", "edit1", "", false))
	v := o.version()
	if v.EffectScope != "native_files" || !v.PathsComplete || len(v.Files) != 1 || !v.Files[0].Exists || v.Files[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) {
		t.Fatalf("bad observation %+v", v)
	}
	for _, id := range []string{"author", "check"} {
		task := &core.Task{ID: id, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: id, Mode: core.ModeDirect}
		observation := o
		if id == "check" {
			task.DependencyTaskIDs = []string{"author"}
			observation = newObservedChanges(p.RootPath)
		}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		_, _, err := e.persistAttemptOutcome(ctx, task, attemptOutcome{employeeID: task.AssignedEmployeeID, observed: observation, finalText: "done"})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, cursor, err := e.resumePromptSince(ctx, parent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	update, _, err := e.resumePromptSince(ctx, parent, cursor)
	if err != nil || strings.Count(update, `"applicability":"stale"`) != 2 || strings.Contains(update, "reuse_if_still_applicable") || !strings.Contains(update, `"title":"author"`) || !strings.Contains(update, `"title":"check"`) {
		t.Fatal(update, err)
	}
	versions, err := s.ChildDeliveryVersions(ctx, parent.ID)
	if err != nil || versions["author"].Files[0] != v.Files[0] || versions["author"].HandoffRevision != 1 {
		t.Fatal("history changed", versions, err)
	}
}

func TestReviewDoesNotSkipIncompleteOrSnapshotChanges(t *testing.T) {
	e, s, parent := reviewFixture(t)
	ctx := t.Context()
	p, _ := s.GetProject(ctx, parent.ProjectID)
	if out, err := exec.Command("git", "init", "-q", p.RootPath).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if _, err := gitref.CaptureTurnRef(ctx, p.RootPath, parent.ID, "before"); err != nil {
		t.Fatal(err)
	}
	dep := &core.Task{ID: "impl", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "work", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, dep); err != nil {
		t.Fatal(err)
	}
	h := BuildHandoff(dep.ID, dep.AssignedEmployeeID, "", "done", "", nil, newObservedChanges(p.RootPath).evidence(), "", 1)
	if err := s.FinalizeTask(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h); err != nil {
		t.Fatal(err)
	}
	gate := &core.Task{ID: "review", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_reviewer", Title: "review", Mode: core.ModeDirect, Kind: core.TaskKindReview, ReadOnly: true, DependencyTaskIDs: []string{dep.ID}}
	if err := s.CreateTask(ctx, gate); err != nil {
		t.Fatal(err)
	}
	reviewTestScope(t, e, gate, "changes")
	if err := os.WriteFile(filepath.Join(p.RootPath, "untracked"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if skipped, err := e.skipIdleReview(ctx, gate); err != nil || skipped {
		t.Fatal("skipped live untracked change", err)
	}
	if _, err := gitref.CaptureTurnRef(ctx, p.RootPath, parent.ID, "after"); err != nil {
		t.Fatal(err)
	}
	if skipped, err := e.skipIdleReview(ctx, gate); err != nil || skipped {
		t.Fatal("skipped snapshot difference", err)
	}
	for _, scope := range []string{"shell_unknown", "unsupported", "overflow"} {
		o := newObservedChanges(p.RootPath)
		switch scope {
		case "shell_unknown":
			o.record("tool_execution_start", toolEvent("tool_execution_start", "bash", "cmd", "", false))
		case "unsupported":
			o.record("tool_execution_start", toolEvent("tool_execution_start", "plugin_call", "plugin", "", false))
		case "overflow":
			for i := range maxObservedFiles + 1 {
				o.add(fmt.Sprintf("path%d", i))
			}
			if len(o.files) != maxObservedFiles || !o.incomplete {
				t.Fatal("no overflow marker")
			}
		}
		v := o.version()
		if v.PathsComplete || scope != "overflow" && scope != v.EffectScope {
			t.Fatal(scope, v)
		}
		if !reviewHasWork([]*core.Task{{Handoff: &core.HandoffContract{TestEvidence: o.evidence()}}}) {
			t.Fatal("review skipped", scope)
		}
	}
}

func TestReverifyNeedsStrictlyLaterApproval(t *testing.T) {
	now := time.Now()
	tasks := []core.Task{{ID: "root"}, {ID: "changes", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "CHANGES_REQUESTED", UpdatedAt: now}, {ID: "approval", Kind: core.TaskKindReview, Status: core.TaskCompleted, ResultSummary: "APPROVE", UpdatedAt: now}}
	if !BuildTurnEvidence(tasks, nil, nil, false).NeedsReverify {
		t.Fatal("equal time does not establish ordering")
	}
	tasks[2].UpdatedAt = now.Add(time.Second)
	if BuildTurnEvidence(tasks, nil, nil, false).NeedsReverify {
		t.Fatal("later explicit approval ignored")
	}
}

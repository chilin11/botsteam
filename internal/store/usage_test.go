package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

func TestTurnUsageUsesLatestRunSnapshotsAndRealAncestry(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	create := func(id, parent, employee string) {
		t.Helper()
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", ParentID: parent, AssignedEmployeeID: employee, Mode: core.ModeDirect, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	create("turn", "", "bot_leader")
	create("child", "turn", "bot_frontend")
	create("nested", "child", "bot_reviewer")
	create("other", "", "bot_frontend")
	run := func(id, task, employee, effective string) {
		t.Helper()
		if err := s.CreateRun(ctx, &core.Run{ID: id, TaskID: task, EmployeeID: employee, ModelID: "configured", EffectiveModel: effective, Status: core.RunStarting}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(task, run string, n int, final bool) {
		t.Helper()
		raw := fmt.Sprintf(`{"usage_scope":"run","usage_final":%t,"tokens":{"input":%d,"output":%d,"cacheRead":%d,"cacheWrite":%d,"total":999999},"contextUsage":{"tokens":%d,"contextWindow":700000}}`, final, n, 2*n, 3*n, 4*n, 100*n)
		if _, err := s.RecordEvent(ctx, task, run, "context_usage", raw); err != nil {
			t.Fatal(err)
		}
	}
	run("yield", "turn", "bot_leader", "old-model")
	snapshot("turn", "yield", 1, false)
	snapshot("turn", "yield", 2, true)
	if err := s.FinishRun(ctx, "yield", core.RunAborted, 130, "yield"); err != nil {
		t.Fatal(err)
	}
	run("resume", "turn", "bot_leader", "actual-model")
	snapshot("turn", "resume", 3, true)
	// Coarse clocks on Windows can tie run started_at; rowid tie-breaker retains chronological insertion.
	if _, err := s.db.Exec(`UPDATE runs SET started_at=(SELECT started_at FROM runs WHERE id='yield') WHERE id='resume'`); err != nil {
		t.Fatal(err)
	}
	// Wrong event.task_id must not poison the last valid snapshot for this run.
	snapshot("other", "resume", 10000, true)
	run("worker", "child", "bot_frontend", "worker-model")
	snapshot("child", "worker", 4, false)
	run("legacy", "nested", "bot_reviewer", "legacy-model")
	if _, err := s.RecordEvent(ctx, "nested", "legacy", "context_usage", `{"tokens":{"input":900000,"output":10,"cacheRead":1,"cacheWrite":0}}`); err != nil {
		t.Fatal(err)
	}
	run("unrelated", "other", "bot_frontend", "other-model")
	snapshot("other", "unrelated", 10000, true)
	for _, id := range []string{"resume", "worker", "legacy", "unrelated"} {
		if err := s.FinishRun(ctx, id, core.RunSettled, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"child", "other"} {
		if err := s.UpdateTaskStatus(ctx, id, core.TaskCompleted); err != nil {
			t.Fatal(err)
		}
	}
	assertHidden := func() {
		t.Helper()
		u, err := s.TurnUsage(ctx, "turn")
		if err != nil {
			t.Fatal(err)
		}
		if u.Ready || u.Tokens != nil || len(u.Bots) != 0 {
			t.Fatalf("intermediate totals escaped: %+v", u)
		}
	}
	assertHidden()
	if err := s.UpdateTaskStatus(ctx, "turn", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	assertHidden() // nested is pending
	if err := s.UpdateTaskStatus(ctx, "nested", core.TaskFailed); err != nil {
		t.Fatal(err)
	}
	u, err := s.TurnUsage(ctx, "turn")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Ready || u.Complete || u.KnownRuns != 3 || u.MissingRuns != 1 || u.PartialRuns != 1 || len(u.Bots) != 3 || u.Tokens == nil || *u.Tokens != (core.TokenUsage{Input: 9, Output: 18, CacheRead: 27, CacheWrite: 36, Total: 90}) {
		t.Fatalf("wrong usage: %+v", u)
	}
	bots := make(map[string]core.BotUsage)
	for _, bot := range u.Bots {
		bots[bot.EmployeeID] = bot
	}
	leader := bots["bot_leader"]
	if leader.Runs != 2 || leader.Tokens.Total != 50 || fmt.Sprint(leader.Models) != "[actual-model old-model]" {
		t.Fatalf("not grouped by actual run models: %+v", leader)
	}
	if u.MainEmployeeID != "bot_leader" || u.MainContext == nil || *u.MainContext.Tokens != 300 || *u.MainContext.ContextWindow != 700000 {
		t.Fatalf("main chat must use the last root snapshot, not child context or summed usage: %+v", u)
	}
	if bots["bot_frontend"].PartialRuns != 1 || bots["bot_reviewer"].KnownRuns != 0 || bots["bot_reviewer"].MissingRuns != 1 {
		t.Fatalf("missing/partial diagnostics: %+v", u.Bots)
	}
	if _, err := s.TurnUsage(ctx, "child"); !errors.Is(err, ErrUsageRootRequired) {
		t.Fatal(err)
	}
	if _, err := s.TurnUsage(ctx, "missing"); !errors.Is(err, ErrUsageTaskNotFound) {
		t.Fatal(err)
	}
}

func TestTurnUsageRejectsUnknownSnapshotsAndUnfinishedRuns(t *testing.T) {
	for _, raw := range []string{`{}`, `{"usage_scope":"unknown"}`, `{"usage_scope":"run"}`, `{"usage_scope":"run","tokens":{}}`, `{"usage_scope":"run","tokens":{"input":-1,"output":0,"cacheRead":0,"cacheWrite":0}}`, `{"usage_scope":"run","tokens":{"input":1.5,"output":0,"cacheRead":0,"cacheWrite":0}}`, `{"usage_scope":"run","tokens":{"input":1000000000001,"output":0,"cacheRead":0,"cacheWrite":0}}`} {
		if _, _, known := usageSnapshot(raw); known {
			t.Fatalf("accepted %s", raw)
		}
	}
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateTask(ctx, &core.Task{ID: "turn", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "turn", Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "run", TaskID: "turn", EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, "turn", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	u, err := s.TurnUsage(ctx, "turn")
	if err != nil || u.Ready || u.Tokens != nil {
		t.Fatalf("unfinished run: %+v %v", u, err)
	}
	if err := s.FinishRun(ctx, "run", core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	u, err = s.TurnUsage(ctx, "turn")
	if err != nil || !u.Ready || u.Complete || u.Tokens != nil || u.MissingRuns != 1 {
		t.Fatalf("unknown is not zero: %+v %v", u, err)
	}
	body, _ := json.Marshal(u)
	var wire map[string]any
	json.Unmarshal(body, &wire)
	if _, ok := wire["tokens"]; ok {
		t.Fatal("unknown totals serialized as zero")
	}
}

func TestTurnContextSnapshotKeepsUnknownSeparateFromUsage(t *testing.T) {
	for _, raw := range []string{`{}`, `{"usage_final":false,"contextUsage":{"tokens":42}}`, `{"usage_final":true,"contextUsage":{"tokens":-1}}`, `{"usage_final":true,"contextUsage":{"contextWindow":0}}`} {
		if turnContextSnapshot(raw) != nil {
			t.Fatalf("accepted invalid or partial snapshot: %s", raw)
		}
	}
	c := turnContextSnapshot(`{"usage_final":true,"tokens":{"total":900000},"contextUsage":{"tokens":null,"contextWindow":700000}}`)
	if c == nil || c.Tokens != nil || *c.ContextWindow != 700000 {
		t.Fatalf("invented occupancy from usage: %+v", c)
	}
}

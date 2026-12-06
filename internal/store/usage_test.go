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
	event := func(task, run, kind, payload string) {
		t.Helper()
		if _, err := s.RecordEvent(ctx, task, run, kind, payload); err != nil {
			t.Fatal(err)
		}
	}
	obs := func(task, run string, call, input int) {
		event(task, run, "model_observation", fmt.Sprintf(`{"call":%d,"settled":true,"tokens":{"input":%d,"cacheRead":70,"cacheWrite":0,"output":9999}}`, call, input))
	}
	// Call reports may arrive out of order; never use another task's record,
	// a child Run's first call, or a later call as the fallback.
	obs("turn", "yield", 2, 900)
	obs("other", "yield", 1, 901)
	obs("turn", "yield", 1, 12)
	obs("turn", "resume", 3, 902)
	obs("child", "worker", 1, 903)
	obs("turn", "worker", 1, 904)
	event("turn", "yield", "session_context", `{"reason":"main_handover"}`)
	event("other", "resume", "session_context", `{"reason":"main_handover"}`)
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
		if u.Ready || u.Tokens != nil || len(u.Bots) != 0 || len(u.MainRuns) != 0 {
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
	if len(u.MainRuns) != 2 {
		t.Fatalf("wanted exactly the root Runs: %+v", u.MainRuns)
	}
	first, next := u.MainRuns[0], u.MainRuns[1]
	if first.RunID != "yield" || first.Model != "old-model" || first.MainHandover == nil || !*first.MainHandover || first.FirstRequest == nil || first.FirstRequest.Input == nil || *first.FirstRequest.Input != 12 || first.FirstRequest.CacheRead == nil || *first.FirstRequest.CacheRead != 70 || first.FirstRequest.CacheWrite == nil || *first.FirstRequest.CacheWrite != 0 {
		t.Fatalf("wrong call 1 metadata: %+v, %+v", first, first.FirstRequest)
	}
	if next.RunID != "resume" || next.FirstRequest != nil || next.MainHandover != nil {
		t.Fatalf("borrowed diagnostics: %+v", next)
	}
	event("turn", "resume", "session_context", `{"reason":"same_conversation"}`)
	event("turn", "resume", "model_observation", `{"call":1,"settled":true,"tokens":{"input":4,"cacheWrite":-1}}`)
	u, err = s.TurnUsage(ctx, "turn")
	if err != nil {
		t.Fatal(err)
	}
	next = u.MainRuns[1]
	if next.MainHandover == nil || *next.MainHandover || next.FirstRequest == nil || next.FirstRequest.Input == nil || *next.FirstRequest.Input != 4 || next.FirstRequest.CacheRead != nil || next.FirstRequest.CacheWrite != nil || u.Tokens.Total != 90 {
		t.Fatalf("partial diagnostic must keep only measured inputs and not affect totals: %+v %+v", next, next.FirstRequest)
	}
	if bots["bot_frontend"].PartialRuns != 1 || bots["bot_reviewer"].KnownRuns != 0 || bots["bot_reviewer"].MissingRuns != 1 {
		t.Fatalf("missing/partial diagnostics: %+v", u.Bots)
	}
	if u.Speed != nil {
		t.Fatal("legacy observations have no request duration")
	}
	speed := func(task, run string, out, ms, calls int) {
		event(task, run, "model_observation", fmt.Sprintf(`{"run_speed":{"output_tokens":%d,"duration_ms":%d,"measured_calls":%d}}`, out, ms, calls))
	}
	speed("turn", "yield", 2, 3000, 1) // aborted Run: partial, not its whole output
	speed("turn", "resume", 2, 40, 1)  // obsolete cumulative observation
	speed("turn", "resume", 6, 1000, 2)
	speed("child", "worker", 8, 4000, 1)  // overlapping model time adds, not wall time
	speed("other", "resume", 10000, 1, 1) // wrong task
	u, err = s.TurnUsage(ctx, "turn")
	want := core.ResponseSpeed{OutputTokens: 16, DurationMS: 8000, MeasuredCalls: 4, Partial: true}
	if err != nil || u.Speed == nil || *u.Speed != want || u.Tokens.Total != 90 {
		t.Fatalf("wrong paired speeds: %+v %v", u, err)
	}
	for _, b := range u.Bots {
		if b.EmployeeID == "bot_reviewer" && b.Speed != nil || b.EmployeeID == "bot_leader" && (b.Speed == nil || b.Speed.OutputTokens != 8 || !b.Speed.Partial) {
			t.Fatal(b)
		}
	}
	cu, err := s.ConversationUsage(ctx, "turn")
	if err != nil || cu.Turns[0].Speed == nil || *cu.Turns[0].Speed != want {
		t.Fatal(cu, err)
	}
	cu.Turns[0].Unsettle()
	if cu.Turns[0].Speed != nil {
		t.Fatal("live conversation round leaked speed")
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
	if _, err := s.RecordEvent(ctx, "turn", "run", "model_observation", `{"call":1,"settled":false,"tokens":{"input":17,"cacheRead":0,"cacheWrite":0}}`); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, "run", core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	u, err = s.TurnUsage(ctx, "turn")
	if err != nil || !u.Ready || u.Complete || u.Tokens != nil || u.MissingRuns != 1 {
		t.Fatalf("unknown is not zero: %+v %v", u, err)
	}
	if len(u.MainRuns) != 1 || u.MainRuns[0].FirstRequest != nil || u.MainRuns[0].MainHandover != nil {
		t.Fatalf("unsettled or absent metadata treated as measured: %+v", u.MainRuns)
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

func TestConversationUsageSumsSettledRoundsIncludingStoppedOnes(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := s.CreateConversation(ctx, "proj_botsteam", "A")
	if err != nil {
		t.Fatal(err)
	}
	root := func(id, conversation, employee, channel string) {
		t.Helper()
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: employee, Mode: core.ModeDirect, Title: id, ConversationID: conversation, Channel: channel}); err != nil {
			t.Fatal(err)
		}
	}
	// Each finished Run contributes n+2n+3n+4n = 10n tokens.
	run := func(id, task, employee string, n int, final bool, status core.RunStatus) {
		t.Helper()
		if err := s.CreateRun(ctx, &core.Run{ID: id, TaskID: task, EmployeeID: employee, ModelID: "m", Status: core.RunStarting}); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			raw := fmt.Sprintf(`{"usage_scope":"run","usage_final":%t,"tokens":{"input":%d,"output":%d,"cacheRead":%d,"cacheWrite":%d}}`, final, n, 2*n, 3*n, 4*n)
			if _, err := s.RecordEvent(ctx, task, id, "context_usage", raw); err != nil {
				t.Fatal(err)
			}
		}
		if status != core.RunStarting {
			if err := s.FinishRun(ctx, id, status, 0, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle := func(id string, status core.TaskStatus) {
		t.Helper()
		if err := s.UpdateTaskStatus(ctx, id, status); err != nil {
			t.Fatal(err)
		}
	}
	root("r1", a.ID, "bot_leader", "")
	if err := s.CreateTask(ctx, &core.Task{ID: "r1-member", ParentID: "r1", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "member"}); err != nil {
		t.Fatal(err)
	}
	run("r1-run", "r1", "bot_leader", 1, true, core.RunSettled)
	run("r1-member-run", "r1-member", "bot_frontend", 5, true, core.RunSettled)
	settle("r1-member", core.TaskCompleted)
	settle("r1", core.TaskCompleted)
	root("r2", a.ID, "bot_leader", "")
	run("r2-run", "r2", "bot_leader", 2, true, core.RunAborted)
	settle("r2", core.TaskCancelled)
	root("r3", a.ID, "bot_leader", "")
	run("r3-run", "r3", "bot_leader", 3, false, core.RunAborted)
	settle("r3", core.TaskInterrupted)
	root("r4", a.ID, "bot_leader", "")
	settle("r4", core.TaskFailed) // failed before any Run: exactly zero, not unknown
	root("r5", a.ID, "bot_leader", "")
	run("r5-run", "r5", "bot_leader", 0, false, core.RunStarting)
	b, err := s.CreateConversation(ctx, "proj_botsteam", "B")
	if err != nil || b.ID == a.ID {
		t.Fatal(b, err)
	}
	root("other", b.ID, "bot_leader", "")
	run("other-run", "other", "bot_leader", 100, true, core.RunSettled)
	settle("other", core.TaskCompleted)
	root("dm-fe", "", "bot_frontend", core.ChannelDirect)
	run("dm-fe-run", "dm-fe", "bot_frontend", 7, true, core.RunSettled)
	settle("dm-fe", core.TaskCompleted)
	root("dm-qa", "", "bot_reviewer", core.ChannelDirect)
	run("dm-qa-run", "dm-qa", "bot_reviewer", 9, true, core.RunSettled)
	settle("dm-qa", core.TaskCompleted)

	// A stopped round reports the tokens it really spent.
	stopped, err := s.TurnUsage(ctx, "r2")
	if err != nil || !stopped.Ready || !stopped.Complete || stopped.Status != core.TaskCancelled || stopped.Tokens == nil || stopped.Tokens.Total != 20 {
		t.Fatalf("stopped round hidden: %+v %v", stopped, err)
	}
	check := func(id string, rounds, counted, live, unknown int, total int64, complete bool) *core.ConversationUsage {
		t.Helper()
		u, err := s.ConversationUsage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if u.Rounds != rounds || u.CountedRounds != counted || u.LiveRounds != live || u.UnknownRounds != unknown || u.Complete != complete || len(u.Turns) != rounds {
			t.Fatalf("%s: %+v", id, u)
		}
		if (u.Tokens == nil) != (counted == 0) || (u.Tokens != nil && u.Tokens.Total != total) {
			t.Fatalf("%s total: %+v", id, u.Tokens)
		}
		// The conversation total is exactly the sum of what each round's own endpoint reports.
		var sum core.TokenUsage
		for _, turn := range u.Turns {
			single, err := s.TurnUsage(ctx, turn.TaskID)
			if err != nil || single.Ready != turn.Ready || single.Status != turn.Status || (single.Tokens == nil) != (turn.Tokens == nil) {
				t.Fatalf("round %s differs from its own endpoint: %+v %+v %v", turn.TaskID, turn, single, err)
			}
			if turn.Tokens != nil {
				if *turn.Tokens != *single.Tokens {
					t.Fatalf("round %s: %+v != %+v", turn.TaskID, turn.Tokens, single.Tokens)
				}
				addUsage(&sum, *turn.Tokens)
			}
		}
		if u.Tokens != nil && *u.Tokens != sum {
			t.Fatalf("%s: total %+v is not the sum of rounds %+v", id, u.Tokens, sum)
		}
		return u
	}
	// r1=10+50, r2=20, r3=30 (partial), r4=0, r5 live.
	u := check("r3", 5, 4, 1, 0, 110, false)
	if u.ConversationID != a.ID || u.PartialRuns != 1 || u.MissingRuns != 0 || u.Tokens.Input != 11 || u.Tokens.CacheWrite != 44 {
		t.Fatalf("conversation A: %+v %+v", u, u.Tokens)
	}
	byID := map[string]core.ConversationTurn{}
	for _, turn := range u.Turns {
		byID[turn.TaskID] = turn
	}
	if byID["r1"].Bots != 2 || byID["r1"].Tokens.Total != 60 || !byID["r1"].Complete || byID["r3"].Complete || byID["r4"].Tokens == nil || byID["r4"].Tokens.Total != 0 || !byID["r4"].Complete || byID["r5"].Ready || byID["r5"].Tokens != nil {
		t.Fatalf("rounds: %+v", u.Turns)
	}
	if _, leaked := byID["other"]; leaked {
		t.Fatal("another conversation leaked into the total")
	}
	// A settled round without any usable snapshot stays unknown, never zero.
	if err := s.FinishRun(ctx, "r5-run", core.RunAborted, 0, ""); err != nil {
		t.Fatal(err)
	}
	settle("r5", core.TaskCancelled)
	if u = check("r1", 5, 4, 0, 1, 110, false); u.MissingRuns != 1 {
		t.Fatalf("unknown round: %+v", u)
	}
	check("other", 1, 1, 0, 0, 1000, true)
	// Direct chats are scoped by their Bot, not by the (empty) conversation id.
	if u = check("dm-fe", 1, 1, 0, 0, 70, true); u.Turns[0].TaskID != "dm-fe" {
		t.Fatalf("direct scope: %+v", u.Turns)
	}
	check("dm-qa", 1, 1, 0, 0, 90, true)
	if _, err := s.ConversationUsage(ctx, "r1-member"); !errors.Is(err, ErrUsageRootRequired) {
		t.Fatal(err)
	}
	if _, err := s.ConversationUsage(ctx, "missing"); !errors.Is(err, ErrUsageTaskNotFound) {
		t.Fatal(err)
	}
	// Unsettling one round (the engine's live-job fence) removes exactly its share.
	u = check("r1", 5, 4, 0, 1, 110, false)
	for i := range u.Turns {
		if u.Turns[i].TaskID == "r1" {
			u.Turns[i].Unsettle()
		}
	}
	if u.Summarize(); u.LiveRounds != 1 || u.CountedRounds != 3 || u.Tokens.Total != 50 {
		t.Fatalf("fenced round still counted: %+v %+v", u, u.Tokens)
	}
}

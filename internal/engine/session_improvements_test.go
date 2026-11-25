package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestRemoteCheckpointPlansIncrementalTurnsWithoutLocalHistory(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	for _, member := range []bool{false, true} {
		t.Run(fmt.Sprint("member=", member), func(t *testing.T) {
			botID := "bot_leader"
			task := &core.Task{ID: "task_remote_root", ProjectID: "proj_botsteam", Mode: core.ModeLeader}
			if member {
				botID = "bot_frontend"
				task.ID, task.ParentID, task.Mode = "task_remote_child", "task_remote_parent", core.ModeDirect
			}
			emp, _ := s.GetEmployee(ctx, botID)
			first := e.planSessionForWorkspace(ctx, task, emp, true)
			if first.kind != sessionFresh {
				t.Fatal("first remote turn was not fresh")
			}
			if err := first.writeMarker(sessionMarker{TaskID: task.ID, TeamSHA: "team", RulesSHA: "rules"}); err != nil {
				t.Fatal(err)
			}
			if first.release != nil {
				first.release()
			}
			resumed := e.planSessionForWorkspace(ctx, task, emp, true)
			if resumed.kind != sessionDelegated || resumed.id != first.id || resumed.file != "" || resumed.marker.RulesSHA != "rules" {
				t.Fatalf("checkpoint-only resume = %+v", resumed)
			}
			if resumed.release != nil {
				resumed.release()
			}
			local := e.planSession(ctx, task, emp)
			if local.kind != sessionFresh || local.id == first.id || local.reason != "history_missing" {
				t.Fatalf("local missing history incorrectly reused: %+v", local)
			}
			if local.release != nil {
				local.release()
			}
		})
	}
}

func TestExplicitLeaderContinuationKeepsScopedMemberHistory(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	create := func(task *core.Task) {
		t.Helper()
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(task *core.Task) {
		t.Helper()
		if err := s.FinalizeTask(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "persisted outcome", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	root := &core.Task{ID: "task_work_original", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "original"}
	create(root)
	child := &core.Task{ID: "task_work_child", ParentID: root.ID, ProjectID: root.ProjectID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "implementation"}
	create(child)
	old := e.planSession(ctx, child, emp)
	if err := os.MkdirAll(old.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old.dir, "history_"+old.id+".jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := old.writeMarker(sessionMarker{TaskID: child.ID, WorkItem: root.ID}); err != nil {
		t.Fatal(err)
	}
	old.release()
	finish(child)
	finish(root)
	next := &core.Task{ID: "task_work_continue", ProjectID: root.ProjectID, AssignedEmployeeID: root.AssignedEmployeeID, Mode: root.Mode, Title: "explicit continuation"}
	if err := s.RetryTask(ctx, root.ID, 0, next); err != nil {
		t.Fatal(err)
	}
	continuedChild := *child
	continuedChild.ID, continuedChild.ParentID = "task_work_next_child", next.ID
	create(&continuedChild)
	continued := e.planSession(ctx, &continuedChild, emp)
	if continued.kind != sessionNewTurn || continued.dir != old.dir || continued.id != old.id || continued.workItemID != root.ID || continued.reason != "explicit_continuation" {
		t.Fatalf("explicit continuation did not reuse: %+v", continued)
	}
	continued.release()
	ordinary := *next
	ordinary.ID = "task_work_unrelated"
	create(&ordinary)
	unrelatedChild := continuedChild
	unrelatedChild.ID, unrelatedChild.ParentID = "task_work_unrelated_child", ordinary.ID
	unrelated := e.planSession(ctx, &unrelatedChild, emp)
	// An ordinary later request keeps its own work item; it may reuse the Bot's
	// conversation session only through the warm-cache rule, never as a continuation.
	if unrelated.workItemID != ordinary.ID || unrelated.reason != "cache_warm" {
		t.Fatalf("ordinary request inherited the old work item: %+v", unrelated)
	}
	unrelated.release()
	// A changed parent conversation cannot inherit a continuation's member history.
	wrongConversation := continuedChild
	wrongConversation.ID, wrongConversation.ConversationID = "task_work_wrong_conversation", "different"
	isolated := e.planSession(ctx, &wrongConversation, emp)
	if isolated.dir == old.dir {
		t.Fatal("conversation boundary was bypassed")
	}
	isolated.release()
	a := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "host-a", CanonicalRoot: "/work", RootIdentity: "inode-a"}
	b := *a
	b.AuthorityID = "host-b"
	if sameWorkItemWorkspace(a, &b) || sameWorkItemWorkspace(a, nil) {
		t.Fatal("remote authority boundary was bypassed")
	}
}

func TestDeliveryCursorFiltersBeforeBudgetAndAcknowledgesOnlyIncluded(t *testing.T) {
	rows := make([]core.Task, 12)
	for i := range rows {
		rows[i] = core.Task{ID: fmt.Sprintf("task_delivery_%d", i), Status: core.TaskCompleted, ResultSummary: fmt.Sprintf("outcome %d", i)}
	}
	first, omitted, pending := readyDeliveriesSince(rows, nil)
	if len(first) != 9 || len(omitted) != 3 || len(pending) != 9 {
		t.Fatal("initial delivery budget/cursor mismatch")
	}
	for _, id := range omitted {
		if pending[id] != "" {
			t.Fatal("omitted result was acknowledged")
		}
	}
	second, omittedAgain, next := readyDeliveriesSince(rows, pending)
	if len(second) != 3 || len(omittedAgain) != 0 || len(next) != 12 || len(pending) != 9 {
		t.Fatal("old deliveries consumed the new-result budget or mutated the input cursor")
	}
	third, omittedThird, _ := readyDeliveriesSince(rows, next)
	if len(third)+len(omittedThird) != 0 {
		t.Fatal("consumed versions were resent")
	}
	rows[0].ResultSummary = "new version"
	changed, _, changedCursor := readyDeliveriesSince(rows, next)
	if len(changed) != 1 || changed[0].TaskID != rows[0].ID || changedCursor[rows[0].ID] == next[rows[0].ID] {
		t.Fatal("updated delivery was skipped")
	}
	// An uncommitted pending cursor is not an acknowledgement: a new/fresh
	// history must receive all outcomes again, including after cancellation.
	replayed, _, _ := readyDeliveriesSince(rows, nil)
	if len(replayed) != 9 {
		t.Fatal("fresh history lost prior delivery context")
	}
}

func TestSessionDiagnosticsPreserveContinuationAccounting(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	defer e.Close(ctx)
	ids := []string{"task_diagnostic_first", "task_diagnostic_second"}
	for index, id := range ids {
		task := &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "diagnostic"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		runID := "run_" + id
		if err := s.CreateRun(ctx, &core.Run{ID: runID, TaskID: id, EmployeeID: task.AssignedEmployeeID, Status: core.RunStarting}); err != nil {
			t.Fatal(err)
		}
		plan, baseline := sessionPlan{kind: sessionFresh, reason: "first_turn", workItemID: id}, "not_needed"
		stats := &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 100, Output: 10, CacheRead: 1000, Total: 1110}}
		if index == 1 {
			plan.kind, plan.reason, baseline = sessionNewTurn, "same_conversation", "known"
			e.baselines.Store(runID, stats.Tokens)
			stats = &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 130, Output: 12, CacheRead: 1200, CacheWrite: 2, Total: 1344}}
		}
		e.emitSessionContext(ctx, id, runID, plan, baseline, 123)
		e.emitRunUsage(ctx, id, runID, stats, true)
		if err := s.FinalizeTask(ctx, id, runID, core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.ListEventsForProject(ctx, "proj_botsteam", 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		if event.Type != "session_context" {
			continue
		}
		var diagnostic struct {
			Mode        string `json:"mode"`
			Baseline    string `json:"baseline"`
			PromptBytes int    `json:"prompt_bytes"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &diagnostic); err != nil {
			t.Fatal(err)
		}
		wantMode, wantBaseline := "fresh", "not_needed"
		if event.TaskID == ids[1] {
			wantMode, wantBaseline = "resume", "known"
		}
		if diagnostic.Mode != wantMode || diagnostic.Baseline != wantBaseline || diagnostic.PromptBytes != 123 {
			t.Fatalf("wrong diagnostic: %s", event.Payload)
		}
		var keys map[string]any
		_ = json.Unmarshal([]byte(event.Payload), &keys)
		if len(keys) != 6 || keys["cache_hit"] != nil || keys["session_file"] != nil || keys["prompt"] != nil {
			t.Fatal("diagnostic leaked context or claimed a provider cache hit")
		}
		seen[event.TaskID] = true
	}
	if !seen[ids[0]] || !seen[ids[1]] {
		t.Fatal("missing fresh/resume diagnostics")
	}
	usage, err := e.GetTurnUsage(ctx, ids[1])
	if err != nil || !usage.Ready || !usage.Complete || usage.Tokens == nil || usage.Tokens.Total != 234 {
		t.Fatalf("continued usage included the old baseline: %+v, %v", usage, err)
	}
}

func TestYieldedTaskKeepsPrivateHistoryAfterEarlierTurnCompletes(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_leader")
	conv, err := s.CreateConversation(ctx, "proj_botsteam", "interleaved")
	if err != nil {
		t.Fatal(err)
	}
	first := &core.Task{ID: "task_interleaved_a", ProjectID: "proj_botsteam", ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Title: "first"}
	second := *first
	second.ID, second.Title = "task_interleaved_b", "second"
	for _, task := range []*core.Task{first, &second} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	write := func(plan sessionPlan, task *core.Task) {
		t.Helper()
		if err := os.MkdirAll(plan.dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(plan.dir, "history_"+plan.id+".jsonl"), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := plan.writeMarker(sessionMarker{TaskID: task.ID, ConfigKey: promptCacheKey(emp, systemPrompt(emp, true))}); err != nil {
			t.Fatal(err)
		}
	}
	shared := e.planSession(ctx, first, emp)
	write(shared, first)
	private := e.planSession(ctx, &second, emp)
	if !private.taskScope || private.dir == shared.dir {
		t.Fatal("second live turn did not isolate")
	}
	write(private, &second)
	if err := s.FinalizeTask(ctx, first.ID, "", core.TaskCompleted, core.RunSettled, "first done", "", nil); err != nil {
		t.Fatal(err)
	}
	resumed := e.planSession(ctx, &second, emp)
	if resumed.kind != sessionDelegated || !resumed.taskScope || resumed.dir != private.dir || resumed.id != private.id {
		t.Fatalf("yielded private turn switched history: %+v", resumed)
	}
	child := &core.Task{ID: "task_interleaved_delivery", ParentID: second.ID, ProjectID: second.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "delivery"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskCompleted, core.RunSettled, "MUST_DELIVER_RESULT", "", nil); err != nil {
		t.Fatal(err)
	}
	text, cursor, err := e.resumePromptSince(ctx, &second, resumed.marker.Deliveries)
	if err != nil || !strings.Contains(text, "MUST_DELIVER_RESULT") || cursor[child.ID] == "" {
		t.Fatal("private resume did not send its pending delivery")
	}
	otherModel := *emp
	otherModel.ModelID = "different-model"
	changed := e.planSession(ctx, &second, &otherModel)
	if changed.kind != sessionDelegated || changed.id != private.id || changed.dir != private.dir {
		t.Fatal("a root task's private history must survive the Bot's model change")
	}
}

func TestMemberWorkItemSupportsExactlyEightContinuationHops(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	defer e.Close(ctx)
	root := &core.Task{ID: "task_chain_0", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "chain"}
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	previous := root
	for hops := 0; hops <= 9; hops++ {
		if hops > 0 {
			next := *root
			next.ID = fmt.Sprintf("task_chain_%d", hops)
			control, err := s.TaskControl(ctx, previous.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RetryTask(ctx, previous.ID, control.Revision, &next); err != nil {
				t.Fatal(err)
			}
			previous = &next
		}
		if err := s.FinalizeTask(ctx, previous.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
			t.Fatal(err)
		}
		child := &core.Task{ID: "task_chain_child", ParentID: previous.ID, ProjectID: previous.ProjectID, ConversationID: previous.ConversationID}
		want := root.ID
		if hops == 9 {
			want = previous.ID
		}
		if got := e.memberWorkItem(ctx, child); got != want {
			t.Fatalf("%d-hop work item = %s, want %s", hops, got, want)
		}
	}
}

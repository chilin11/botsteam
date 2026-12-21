package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestRunCacheKeyAndSessionAffinityUnifyConcurrentAndReadOnlyShards(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "affinity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_backend_senior")
	leader, _ := s.GetEmployee(ctx, "bot_leader")
	sys := systemPrompt(emp, false)
	leadSys := systemPrompt(leader, true)

	parent := &core.Task{ID: "parent-aff", ProjectID: "proj_botsteam", AssignedEmployeeID: leader.ID, Mode: core.ModeLeader, Title: "Audit"}
	if err := s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	rw1 := &core.Task{ID: "rw-1", ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "RW 1"}
	rw2 := &core.Task{ID: "rw-2", ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "RW 2"}
	ro1 := &core.Task{ID: "ro-1", ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "RO 1", ReadOnly: true}
	ro2 := &core.Task{ID: "ro-2", ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "RO 2", ReadOnly: true}

	// Ordinary local read-write cache key preserves promptCacheKey verbatim;
	// read-only and SSH toolsets get distinct stable keys.
	if got := runCacheKey(emp, sys, rw1, false); got != promptCacheKey(emp, sys) {
		t.Fatalf("rw cache key changed: %q vs %q", got, promptCacheKey(emp, sys))
	}
	roKey := runCacheKey(emp, sys, ro1, false)
	sshKey := runCacheKey(emp, sys, rw1, true)
	sshROKey := runCacheKey(emp, sys, ro1, true)
	if roKey != runCacheKey(emp, sys, ro2, false) || roKey == promptCacheKey(emp, sys) || sshKey == promptCacheKey(emp, sys) || sshROKey == roKey || sshROKey == sshKey {
		t.Fatalf("tool-mode cache keys collided: rw=%q ro=%q ssh=%q ssh-ro=%q", promptCacheKey(emp, sys), roKey, sshKey, sshROKey)
	}

	// Concurrent same-Bot RW shards isolate mutable JSONL, yet share affinity.
	p1 := e.planSession(ctx, rw1, emp)
	defer p1.release()
	p2 := e.planSession(ctx, rw2, emp)
	if !p2.taskScope || p2.dir == p1.dir {
		t.Fatalf("concurrent rw shards shared session dir: %+v vs %+v", p1, p2)
	}
	aff1 := sessionAffinity(rw1, emp, sys, p1, false, "run-1")
	aff2 := sessionAffinity(rw2, emp, sys, p2, false, "run-2")
	if aff1 == "" || aff1 != aff2 || aff1 != p1.id {
		t.Fatalf("concurrent rw shards split affinity: %q vs %q (plan1=%q)", aff1, aff2, p1.id)
	}

	// Read-only shards use fresh isolated sessions (no disk dir) and share one affinity.
	pro1 := e.planSession(ctx, ro1, emp)
	pro2 := e.planSession(ctx, ro2, emp)
	if pro1.dir != "" || pro1.kind != sessionFresh || pro1.reason != "read_only_isolated" {
		t.Fatalf("read-only shard not cleanly isolated: %+v", pro1)
	}
	roAff1 := sessionAffinity(ro1, emp, sys, pro1, false, "run-ro-1")
	roAff2 := sessionAffinity(ro2, emp, sys, pro2, false, "run-ro-2")
	if roAff1 == "" || roAff1 != roAff2 || roAff1 == aff1 {
		t.Fatalf("read-only shards affinity mismatch: ro1=%q ro2=%q rw=%q", roAff1, roAff2, aff1)
	}

	// Root chat affinity remains tied to its persisted conversation session ID.
	leadPlan := e.planSession(ctx, parent, leader)
	leadAff := sessionAffinity(parent, leader, leadSys, leadPlan, false, "run-lead")
	if leadAff != leadPlan.id || leadAff == roAff1 {
		t.Fatalf("root affinity changed: got=%q want=%q", leadAff, leadPlan.id)
	}
}

func TestPrefixStaggerSingleFlightWarmupCancelAndFailure(t *testing.T) {
	now := time.Now()
	p := newPrefixStagger()
	p.cap = 2 * time.Second
	p.now = func() time.Time { return now }

	// 1. Cold start: first arrival proceeds immediately, siblings wait until observeRun.
	staggered1, rel1, err := p.enter(context.Background(), "run-1", "k1", 5*time.Minute)
	if err != nil || staggered1 {
		t.Fatalf("first arrival should not wait: staggered=%t err=%v", staggered1, err)
	}
	defer rel1()

	var wg sync.WaitGroup
	waited := make(chan bool, 2)
	for _, id := range []string{"run-2", "run-3"} {
		wg.Add(1)
		go func(runID string) {
			defer wg.Done()
			st, rel, err := p.enter(context.Background(), runID, "k1", 5*time.Minute)
			if err != nil {
				t.Errorf("%s error: %v", runID, err)
				return
			}
			defer rel()
			waited <- st
		}(id)
	}
	select {
	case <-waited:
		t.Fatal("sibling bypassed cold-start single-flight before leader streamed")
	case <-time.After(40 * time.Millisecond):
	}
	p.observeRun("run-1")
	wg.Wait()
	if len(waited) != 2 || !<-waited || !<-waited {
		t.Fatal("waiting siblings did not wake as staggered waiters after observeRun")
	}

	if _, exists := p.evidence["k1"]; exists {
		t.Fatal("stream alone counted as a cache sample")
	}
	p.observeFirst("run-1", parseCacheObservation(`{"call":1,"settled":true,"tokens":{"cacheRead":1024}}`))
	// 2. Warm prefix: subsequent arrival proceeds immediately with zero wait.
	staggered4, rel4, err := p.enter(context.Background(), "run-4", "k1", 5*time.Minute)
	if err != nil || staggered4 {
		t.Fatalf("warm prefix unexpectedly staggered: staggered=%t err=%v", staggered4, err)
	}
	rel4()

	// 3. Zero cache window (non-caching model): never staggers.
	st, rel0, err := p.enter(context.Background(), "run-0", "k-nocache", 0)
	if err != nil || st {
		t.Fatalf("non-caching model staggered: st=%t err=%v", st, err)
	}
	rel0()

	// 4. Leader fails before streaming: release unblocks waiter without marking warm.
	_, relFail, err := p.enter(context.Background(), "run-fail", "k2", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		st, rel, err := p.enter(context.Background(), "run-after-fail", "k2", 5*time.Minute)
		if err == nil {
			rel()
		}
		done <- (err == nil && st)
	}()
	time.Sleep(30 * time.Millisecond)
	relFail()
	if !<-done {
		t.Fatal("leader release did not unblock waiter")
	}
	p.mu.Lock()
	_, markedWarm := p.evidence["k2"]
	p.mu.Unlock()
	if markedWarm {
		t.Fatal("failed leader without stream response must not mark prefix warm")
	}

	// 5. Context cancellation unblocks waiting sibling immediately.
	_, relHold, _ := p.enter(context.Background(), "run-hold", "k3", 5*time.Minute)
	defer relHold()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelErr := make(chan error, 1)
	go func() {
		_, _, err := p.enter(cancelCtx, "run-cancel", "k3", 5*time.Minute)
		cancelErr <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-cancelErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 6. Safety cap unblocks sibling even when leader never streams.
	p.cap = 40 * time.Millisecond
	_, relCap, _ := p.enter(context.Background(), "run-stall", "k4", 5*time.Minute)
	defer relCap()
	start := time.Now()
	stCap, relWait, err := p.enter(context.Background(), "run-cap-wait", "k4", 5*time.Minute)
	if err != nil || !stCap || time.Since(start) > time.Second {
		t.Fatalf("cap did not bound wait cleanly: st=%t err=%v elapsed=%v", stCap, err, time.Since(start))
	}
	relWait()
}

func TestReadOnlyDelegationPersistenceValidationMemoryConvergenceAndRetry(t *testing.T) {
	e, s, parent, parentJob := planFixture(t)
	ctx := context.Background()
	p, _ := s.GetProject(ctx, parent.ProjectID)
	os.WriteFile(filepath.Join(p.RootPath, "AGENTS.md"), []byte("SHARED_RO_RULE"), 0o600)

	// Reject contradictory read_only + required_tools:["shell"].
	bad := DelegationPlan{
		ID: "bad-ro-shell", Summary: "Audit",
		Tasks: []PlannedWork{{
			Key: "acp", EmployeeID: "bot_backend_senior", Title: "Audit ACP", Description: "Inspect ACP", Acceptance: "Report findings",
			ReadOnly: true, Assessment: &WorkAssessment{Class: "routine", Reason: "read-only shard", RequiredTools: []string{"files", "shell"}},
		}},
	}
	if _, err := e.DelegatePlan(ctx, parent.ID, bad); err == nil || !strings.Contains(err.Error(), "read_only") {
		t.Fatalf("contradictory read_only + shell accepted: %v", err)
	}

	// Multiple read-only shards on the SAME Bot succeed and persist ReadOnly.
	good := DelegationPlan{
		ID: "ro-fanout", Summary: "Parallel read-only audit",
		Tasks: []PlannedWork{
			{Key: "acp", EmployeeID: "bot_backend_senior", Title: "Audit ACP", Description: "Inspect internal/acp", Acceptance: "Report findings", ReadOnly: true, Assessment: &WorkAssessment{Class: "routine", Reason: "ACP shard", RequiredTools: []string{"files"}}},
			{Key: "eng", EmployeeID: "bot_backend_senior", Title: "Audit engine", Description: "Inspect internal/engine", Acceptance: "Report findings", ReadOnly: true, Assessment: &WorkAssessment{Class: "routine", Reason: "Engine shard", RequiredTools: []string{"files"}}},
		},
	}
	receipt, err := e.DelegatePlan(ctx, parent.ID, good)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Tasks) != 2 || !receipt.Tasks[0].ReadOnly || !receipt.Tasks[1].ReadOnly {
		t.Fatalf("receipt missing read_only: %+v", receipt.Tasks)
	}
	child1, err := s.GetTask(ctx, receipt.Tasks[0].TaskID)
	child2, err := s.GetTask(ctx, receipt.Tasks[1].TaskID)
	if err != nil || child1 == nil || child2 == nil || !child1.ReadOnly || !child2.ReadOnly {
		t.Fatalf("persisted children missing ReadOnly: %+v %+v", child1, child2)
	}

	// Prompt assembly keeps shared project rules BEFORE per-task read_only metadata.
	emp, _ := s.GetEmployee(ctx, "bot_backend_senior")
	a, _, _, err := e.assemble(ctx, child1, p, emp, p.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := e.assemble(ctx, child2, p, emp, p.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	common := 0
	for common < len(a.full) && common < len(b.full) && a.full[common] == b.full[common] {
		common++
	}
	if !strings.Contains(a.full[:common], "SHARED_RO_RULE") || !strings.Contains(a.full, `"read_only":true`) || strings.Index(a.full, `"read_only":true`) < strings.Index(a.full, "SHARED_RO_RULE") {
		t.Fatalf("read_only broke shared cacheable prefix: shared=%q", a.full[:common])
	}

	// Read-only tasks cannot mutate memory or skills via RuntimeTool, but can search.
	for _, tool := range []struct{ name, args string }{
		{"memory_save", `{"title":"t","content":"c","scope":"project"}`},
		{"memory_forget", `{"id":"mem_1","revision":1}`},
		{"skill_save", `{"name":"s","description":"d","body":"b"}`},
	} {
		if _, err := e.RuntimeTool(ctx, child1.ID, tool.name, json.RawMessage(tool.args)); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("read-only task allowed %s: %v", tool.name, err)
		}
	}
	if _, err := e.RuntimeTool(ctx, child1.ID, "memory_search", json.RawMessage(`{"query":"audit"}`)); err != nil {
		t.Fatalf("read-only task blocked memory_search: %v", err)
	}

	// Single delegate_task supports read_only and rejects shell.
	if _, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"bot_backend_senior","title":"RO bad","description":"inspect","read_only":true,"assessment":{"work_class":"routine","selection_reason":"check","required_tools":["shell"]}}`)); err == nil {
		t.Fatal("delegate_task accepted read_only with shell")
	}
	singleRes, err := e.RuntimeTool(ctx, parent.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"bot_backend_senior","title":"RO single","description":"inspect web","read_only":true,"assessment":{"work_class":"routine","selection_reason":"single read-only shard","required_tools":["files"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	singleMap := singleRes.(map[string]any)
	singleTask, _ := s.GetTask(ctx, singleMap["task_id"].(string))
	if singleTask == nil || !singleTask.ReadOnly || singleMap["read_only"] != true {
		t.Fatalf("delegate_task did not persist read_only: %+v %+v", singleMap, singleTask)
	}

	// Leader takeover preserves read_only flag on failed read-only child.
	failedRO := *child1
	failedRO.Status = core.TaskFailed
	takeovers, _ := leaderTakeoverPacket([]core.Task{failedRO}, &core.TaskControl{}, nil, nil)
	if len(takeovers) != 1 || !takeovers[0].ReadOnly {
		t.Fatalf("leader takeover dropped read_only: %+v", takeovers)
	}

	// RetryTask preserves ReadOnly across continuation while the Leader waits for children.
	e.setPhase(parentJob, "waiting_children")
	if err := s.FinalizeTask(ctx, child1.ID, "", core.TaskFailed, core.RunFailed, "transient error", "err", nil); err != nil {
		t.Fatal(err)
	}
	ctrl, err := s.TaskControl(ctx, child1.ID)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := e.RetryTask(ctx, child1.ID, RetryRequest{Revision: ctrl.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if !retried.ReadOnly {
		t.Fatalf("RetryTask dropped ReadOnly flag: %+v", retried)
	}
}

func TestPolicyIncludesSameBotShardingReadOnlyAndMemoryConvergence(t *testing.T) {
	for _, want := range []string{
		"multiple shards of the same capable member",
		"Set read_only=true",
		"separate non-read-only task in the same batch",
		"read_only=true stays read-only",
	} {
		if !strings.Contains(leaderPolicy, want) {
			t.Fatalf("leaderPolicy missing %q", want)
		}
	}
	if !strings.Contains(knowledgePolicy, "avoid writing fragmented project memory from individual shards") {
		t.Fatal("knowledgePolicy missing parallel memory write convergence guidance")
	}
	if !strings.Contains(basePolicy, "Tasks marked read_only cannot edit files") {
		t.Fatal("basePolicy missing read_only member rule")
	}
}

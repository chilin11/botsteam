package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/piruntime"
)

func TestACPCoordinatorRequiresExactInteractiveRoot(t *testing.T) {
	e := &Engine{opts: Options{ACPTransport: func(func(string) string) piruntime.TransportFactory { return nil }, SSHMCPAvailable: func() bool { return true }}}
	p := &core.Project{LeaderEmployeeID: "lead"}
	emp := &core.Employee{ID: "lead", Role: "leader", ProviderID: core.ACPProviderID}
	root := core.Task{ID: "parent", Mode: core.ModeLeader, AssignedEmployeeID: emp.ID}
	ui := context.WithValue(context.Background(), interactiveMacKey{}, true)
	grant := acpRootContext(ui, &root, p)
	for _, remote := range []bool{false, true} {
		if err := e.acpRunAllowed(grant, &root, emp, remote); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*core.Task)
	}{
		{"other task", func(t *core.Task) { t.ID = "other" }}, {"wrong owner", func(t *core.Task) { t.AssignedEmployeeID = "member" }},
		{"member", func(t *core.Task) { t.ParentID = "other" }}, {"review gate", func(t *core.Task) { t.Kind = core.TaskKindReview }},
		{"loop", func(t *core.Task) { t.Loop = &core.LoopConfig{} }}, {"direct", func(t *core.Task) { t.Mode = core.ModeDirect }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := root
			tc.mutate(&task)
			if !errors.Is(e.acpRunAllowed(grant, &task, emp, false), core.ErrACPSolo) {
				t.Fatal("out-of-scope ACP run accepted")
			}
		})
	}
	if err := e.acpRunAllowed(acpRootContext(context.Background(), &root, p), &root, emp, false); !errors.Is(err, core.ErrACPSolo) {
		t.Fatal("untrusted submit accepted")
	}
	emp.ToolCapabilities = []string{"files"}
	if err := e.acpRunAllowed(grant, &root, emp, false); !errors.Is(err, core.ErrACPSolo) {
		t.Fatal("planning disabled")
	}
}

func TestACPCoordinatorResumeRestoresConfirmedCorrectionsOnlyOnColdStart(t *testing.T) {
	e, db, root, _ := planFixture(t)
	ctx := context.Background()
	const correction = "keep the existing config"
	if _, err := db.QueueSteer(ctx, "steer_prior", root.ID, "old", correction); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimSteer(ctx, root.ID, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeliverSteer(ctx, root.ID, "old", "steer_prior", correction); err != nil {
		t.Fatal(err)
	}
	for _, same := range []bool{true, false} {
		plan := sessionPlan{kind: sessionDelegated, marker: sessionMarker{ACPSessionID: "original"}}
		effective := piruntime.EffectiveSettings{ACPResumed: true, SessionID: "changed"}
		if same {
			effective.SessionID = "original"
		}
		prompt := promptPayload{full: "next instruction"}
		if err := e.restoreACPRoot(ctx, root, &plan, &prompt, &effective, "full task reconstruction"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prompt.full, "next instruction") || !strings.Contains(prompt.full, resumeInstruction) || strings.Contains(prompt.full, "full task reconstruction") == same || strings.Contains(prompt.full, correction) == same {
			t.Fatalf("same=%v: %s", same, prompt.full)
		}
	}
}

func TestACPCoordinatorBindingsExpireAcrossYield(t *testing.T) {
	e, _, root, j := planFixture(t)
	e.mu.Lock()
	j.ctx = context.WithValue(j.ctx, acpScopeKey{}, acpScope{task: root.ID, leader: true})
	j.runProvider, j.runID, j.phase = core.ACPProviderID, "one", "running"
	e.activeRuns[root.ID] = &piruntime.Client{}
	e.mu.Unlock()
	if !e.ACPCoordinatorRunActive(root.ID, "one") {
		t.Fatal("live leader blocked")
	}
	e.mu.Lock()
	j.phase = "waiting_children"
	e.mu.Unlock()
	if e.ACPCoordinatorRunActive(root.ID, "one") {
		t.Fatal("parked leader kept live binding or rejected supplement")
	}
	e.mu.Lock()
	j.runID, j.phase = "two", "running"
	e.mu.Unlock()
	if e.ACPCoordinatorRunActive(root.ID, "one") || !e.ACPCoordinatorRunActive(root.ID, "two") {
		t.Fatal("wrong run after resume")
	}
	e.mu.Lock()
	delete(e.activeRuns, root.ID)
	e.mu.Unlock()
}

func TestACPCoordinatorRosterIncludesSelfNotAsTarget(t *testing.T) {
	e, s, root, _ := planFixture(t)
	ctx := context.Background()
	p, err := s.GetProject(ctx, root.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	leader, err := s.GetEmployee(ctx, p.LeaderEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	leader.ProviderID, leader.ModelID = core.ACPProviderID, "fixture"
	if err = s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	ctx = context.WithValue(ctx, acpScopeKey{}, acpScope{task: root.ID, leader: true})
	r := e.routesFor(ctx, root, p)
	if r.available(leader, nil) == nil {
		t.Fatal("recursive target")
	}
	dir, err := e.teamDirectory(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if out := dir.(map[string]any); out["can_delegate"] != true || out["leader_id"] != leader.ID {
		t.Fatal(out)
	}
	payload, _, _, err := e.assemble(ctx, root, p, leader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload.full, "team_directory") || !strings.Contains(payload.system, leaderPolicy) {
		t.Fatal("missing shared team context")
	}
}

func TestACPCoordinatorLazyRebuildSkippedOnResumeAndUsedOnColdStart(t *testing.T) {
	e, db, root, _ := planFixture(t)
	ctx := context.Background()
	const correction = "preserve lazy coordinator path"
	if _, err := db.QueueSteer(ctx, "steer_lazy", root.ID, "old", correction); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimSteer(ctx, root.ID, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeliverSteer(ctx, root.ID, "old", "steer_lazy", correction); err != nil {
		t.Fatal(err)
	}

	// Case 1: Native session resumes with matching ID -> lazy rebuild must NEVER be called.
	rebuilds := 0
	rebuild := func() (promptPayload, error) {
		rebuilds++
		return promptPayload{
			full:           "REBUILT_FULL_CONTEXT",
			instructions:   []instructionSnapshot{{Path: "AGENTS.md", SHA256: "abc"}},
			deliveryCursor: map[string]string{"child_1": "completed:1"},
		}, nil
	}
	plan := sessionPlan{kind: sessionDelegated, marker: sessionMarker{ACPSessionID: "native-1"}}
	prompt := promptPayload{full: "queued steer tail"}
	effective := piruntime.EffectiveSettings{ACPResumed: true, SessionID: "native-1"}
	if err := e.restoreACPRootWith(ctx, root, &plan, &prompt, &effective, "", rebuild, 0); err != nil {
		t.Fatal(err)
	}
	if rebuilds != 0 {
		t.Fatalf("resumed coordinator invoked lazy rebuild %d times, want 0", rebuilds)
	}
	if strings.Contains(prompt.full, "REBUILT_FULL_CONTEXT") || !strings.Contains(prompt.full, "queued steer tail") || !strings.Contains(prompt.full, resumeInstruction) {
		t.Fatalf("unexpected resumed prompt: %s", prompt.full)
	}

	// Case 2: Native session ID changed -> lazy rebuild runs once and populates context + cursor + corrections.
	plan2 := sessionPlan{kind: sessionDelegated, marker: sessionMarker{ACPSessionID: "native-1"}}
	prompt2 := promptPayload{full: "queued steer tail"}
	effective2 := piruntime.EffectiveSettings{ACPResumed: false, SessionID: "native-2"}
	if err := e.restoreACPRootWith(ctx, root, &plan2, &prompt2, &effective2, "", rebuild, 0); err != nil {
		t.Fatal(err)
	}
	if rebuilds != 1 {
		t.Fatalf("cold-start coordinator invoked lazy rebuild %d times, want 1", rebuilds)
	}
	if !strings.Contains(prompt2.full, "REBUILT_FULL_CONTEXT") || !strings.Contains(prompt2.full, correction) || !strings.Contains(prompt2.full, "queued steer tail") {
		t.Fatalf("unexpected cold-start prompt: %s", prompt2.full)
	}
	if strings.Index(prompt2.full, correction) < strings.Index(prompt2.full, "REBUILT_FULL_CONTEXT") || !strings.HasSuffix(prompt2.full, "queued steer tail") {
		t.Fatal("cold recovery reordered user input", prompt2.full)
	}
	if prompt2.deliveryCursor["child_1"] != "completed:1" || len(prompt2.instructions) != 1 {
		t.Fatalf("lazy rebuild metadata not preserved: cursor=%v instructions=%v", prompt2.deliveryCursor, prompt2.instructions)
	}
}

func TestStartTurnSnapshotParallelAndCancel(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.txt")
	runGit("commit", "-q", "-m", "init")

	p := &core.Project{ID: "p1", RootPath: repo}
	task := &core.Task{ID: "task_snap_parallel"}
	waitSnap, stopSnap := startTurnSnapshot(context.Background(), nil, p, task, repo, "before")
	defer stopSnap()
	waitSnap()
	if _, ok := gitref.ResolveRef(context.Background(), repo, "refs/botsteam/turns/"+task.ID+"/before"); !ok {
		t.Fatal("expected hidden before turn ref to exist after wait")
	}

	// Cancelled context must converge immediately without hanging or leaking.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, stopCancelled := startTurnSnapshot(cancelled, nil, p, &core.Task{ID: "task_snap_cancel"}, repo, "before")
	stopCancelled()
}

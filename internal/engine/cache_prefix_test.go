package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Prompt-cache contract: two different Leader tasks in one project must share
// the system prompt AND the start of the first message (team directory, project,
// rules); task-specific fields (task_id, goal) may only appear after that.
func TestFirstMessageKeepsSharedContentBeforeTaskFields(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	defer e.Close(ctx)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("SHARED_PROJECT_RULE"), 0o600)
	p, _ := s.GetProject(ctx, "proj_botsteam")
	emp, _ := s.GetEmployee(ctx, "bot_leader")
	build := func(id, title string) promptPayload {
		task := &core.Task{ID: id, ProjectID: p.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Title: title}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		prompt, _, _, err := e.assemble(ctx, task, p, emp, root)
		if err != nil {
			t.Fatal(err)
		}
		return prompt
	}
	a, b := build("task_first_aaaa", "First goal"), build("task_second_bbb", "Second goal")
	if a.system != b.system || strings.Contains(a.system, "task_first") {
		t.Fatal("system prompt must be identical across tasks and contain no task data")
	}
	common := 0
	for common < len(a.full) && common < len(b.full) && a.full[common] == b.full[common] {
		common++
	}
	shared := a.full[:common]
	for _, want := range []string{`"team_directory"`, `"id":"bot_frontend"`, `"project_id":"proj_botsteam"`, "SHARED_PROJECT_RULE"} {
		if !strings.Contains(shared, want) {
			t.Fatalf("%s must be in the shared cacheable prefix; shared=%q", want, shared)
		}
	}
	if strings.Contains(shared, "task_first") || strings.Index(a.full, `"task_id"`) < strings.Index(a.full, "SHARED_PROJECT_RULE") {
		t.Fatal("task-specific fields must come after the shared team/project content")
	}
}

// Root chat work continues one persisted session per conversation (PI-Desktop
// style); members stay isolated; a waiting turn never shares its session.
func TestChatSessionPlanAndPrompts(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: dir})
	defer e.Close(ctx)
	leader, _ := s.GetEmployee(ctx, "bot_leader")
	front, _ := s.GetEmployee(ctx, "bot_frontend")
	mk := func(id, conv string) *core.Task {
		task := &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: leader.ID, Mode: core.ModeLeader, Title: "Goal " + id, ConversationID: conv}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	convOne, err := s.CreateConversation(ctx, "proj_botsteam", "one")
	if err != nil {
		t.Fatal(err)
	}
	first := mk("task_turn_1", convOne.ID)
	p1 := e.planSession(ctx, first, leader)
	if p1.kind != sessionFresh || p1.taskScope || !strings.HasPrefix(filepath.Base(p1.dir), "c-") || p1.id != "bt-"+filepath.Base(p1.dir) {
		t.Fatalf("first turn plan = %+v", p1)
	}
	memberSession := e.planSession(ctx, &core.Task{ID: "w1", ProjectID: first.ProjectID, ConversationID: first.ConversationID, ParentID: first.ID, Mode: core.ModeDirect}, front)
	if memberSession.dir == "" || memberSession.dir == p1.dir || !strings.HasPrefix(filepath.Base(memberSession.dir), "w-") || memberSession.taskScope {
		t.Fatal("members need a separate persisted conversation/member session")
	}
	memberSession.release()
	if p := e.planSession(ctx, &core.Task{ID: "r1", Kind: core.TaskKindReview}, front); p.dir != "" {
		t.Fatal("review gates must stay isolated")
	}
	// A session file without a marker never received a full turn: start fresh.
	os.MkdirAll(p1.dir, 0o700)
	os.WriteFile(filepath.Join(p1.dir, "s.jsonl"), []byte("{}"), 0o600)
	if p := e.planSession(ctx, first, leader); p.kind != sessionFresh {
		t.Fatal("unmarked session must not be continued")
	}
	os.MkdirAll(p1.dir, 0o700)
	os.WriteFile(filepath.Join(p1.dir, "s.jsonl"), []byte("{}"), 0o600)
	team, _ := e.teamMembers(ctx)
	prompt := promptPayload{instructions: []instructionSnapshot{{Path: "AGENTS.md", Content: "RULE"}}}
	teamSHA, rulesSHA := contextHashes(prompt, team)
	p1.writeMarker(sessionMarker{TaskID: first.ID, TeamSHA: teamSHA, RulesSHA: rulesSHA})
	if p := e.planSession(ctx, first, leader); p.kind != sessionDelegated {
		t.Fatal("same Leader task after delegation resumes with deliveries")
	}
	second := mk("task_turn_2", convOne.ID)
	// While turn 1 still waits for members, turn 2 must not interleave into its session.
	if p := e.planSession(ctx, second, leader); !p.taskScope || p.dir == p1.dir {
		t.Fatalf("waiting turn must keep its session: %+v", p)
	}
	s.UpdateTaskStatus(ctx, first.ID, core.TaskCompleted)
	p2 := e.planSession(ctx, second, leader)
	if p2.kind != sessionNewTurn || p2.dir != p1.dir {
		t.Fatalf("next turn must continue the conversation session: %+v", p2)
	}
	text := newTurnPrompt(second, prompt, team, "bot_reviewer", nil, p2.marker)
	if !strings.HasPrefix(text, "New user request in this same conversation") || !strings.Contains(text, "task_turn_2") || strings.Contains(text, "team_directory") || strings.Contains(text, "RULE") || !strings.Contains(text, "Task goal: Goal task_turn_2") {
		t.Fatalf("unchanged team/rules must not be resent: %q", text)
	}
	changed := promptPayload{instructions: []instructionSnapshot{{Path: "AGENTS.md", Content: "RULE_V2"}}}
	if text = newTurnPrompt(second, changed, team, "", nil, p2.marker); !strings.Contains(text, "RULE_V2") || strings.Contains(text, "team_directory") {
		t.Fatal("changed project rules must be sent again")
	}
	if p := e.planSession(ctx, &core.Task{ID: "task_other", ConversationID: "conv_two", ProjectID: "proj_botsteam", Mode: core.ModeLeader}, leader); p.dir == p1.dir {
		t.Fatal("another conversation must not share the session")
	}
	other := *leader
	other.ModelID = "another-model"
	if p := e.planSession(ctx, second, &other); p.dir == p1.dir {
		t.Fatal("switching model starts a separate session")
	}
	direct := e.planSession(ctx, &core.Task{ID: "dm1", Channel: core.ChannelDirect, ProjectID: "proj_botsteam", Mode: core.ModeDirect}, front)
	if !strings.HasPrefix(filepath.Base(direct.dir), "d-") || direct.taskScope {
		t.Fatalf("direct chat session = %+v", direct)
	}
	if k1 := promptCacheKey(leader, "sys"); k1 != promptCacheKey(leader, "sys") || !strings.HasPrefix(k1, "bt-") || k1 == promptCacheKey(front, "sys") || k1 == promptCacheKey(leader, "other") {
		t.Fatal("cache key must be stable per member+model+system and differ otherwise")
	}
	// Startup pruning: finished task-scoped sessions and idle chat sessions go.
	taskDir := filepath.Join(dir, "t-"+first.ID)
	os.MkdirAll(taskDir, 0o700)
	old := time.Now().Add(-sessionRetention - time.Hour)
	os.Chtimes(p1.dir, old, old)
	e.pruneSessions(ctx)
	if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
		t.Fatal("finished task-scoped session must be pruned")
	}
	if _, err := os.Stat(p1.dir); !os.IsNotExist(err) {
		t.Fatal("idle chat session must be pruned")
	}
}

func TestRunStatsExcludeEarlierTurns(t *testing.T) {
	e := &Engine{}
	e.baselines.Store("run1", piruntime.TokenCounts{Input: 100, CacheRead: 1000, Output: 50, Total: 1150})
	got := e.runStats("run1", &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 130, CacheRead: 1900, Output: 70, Total: 2100}})
	if got.Tokens != (piruntime.TokenCounts{Input: 30, CacheRead: 900, Output: 20, Total: 950}) {
		t.Fatalf("per-run usage = %+v", got.Tokens)
	}
	if same := (&piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 5}}); e.runStats("fresh", same) != same {
		t.Fatal("fresh runs report Pi stats unchanged")
	}
}

func TestMemberSessionContinuesAcrossLeaderTurnsAndIsolatesConcurrentWork(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "member.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	parent := &core.Task{ID: "parent-one", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "First project round"}
	if err := s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	nextParent := &core.Task{ID: "parent-two", ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Continue the same project"}
	if err := s.CreateTask(ctx, nextParent); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "member-one", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "First member work"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	first := e.planSession(ctx, child, emp)
	if first.kind != sessionFresh || first.release == nil {
		t.Fatal("first member session was not claimed")
	}
	os.MkdirAll(first.dir, 0700)
	os.WriteFile(filepath.Join(first.dir, "history.jsonl"), []byte("{}"), 0600)
	first.writeMarker(sessionMarker{TaskID: child.ID})
	next := &core.Task{ID: "member-two", ProjectID: parent.ProjectID, ParentID: nextParent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Continue existing page"}
	if err := s.CreateTask(ctx, next); err != nil {
		t.Fatal(err)
	}
	parallel := e.planSession(ctx, next, emp)
	if !parallel.taskScope || parallel.dir == first.dir || parallel.release != nil {
		t.Fatal("concurrent same-Bot work shared a mutable JSONL session")
	}
	first.release()
	if err := s.FinalizeTask(ctx, child.ID, "", core.TaskCompleted, core.RunSettled, "Existing page and decisions", "", nil); err != nil {
		t.Fatal(err)
	}
	continued := e.planSession(ctx, next, emp)
	defer continued.release()
	if continued.kind != sessionNewTurn || continued.dir != first.dir || continued.id != first.id {
		t.Fatal("same Bot's next project round did not reuse its session")
	}
	for _, change := range []string{"project", "conversation", "member", "model"} {
		other, member := *next, *emp
		switch change {
		case "project":
			other.ProjectID = "another-project"
		case "conversation":
			other.ConversationID = "another-conversation"
		case "member":
			member.ID = "another-bot"
		case "model":
			member.ModelID = "another-model"
		}
		isolated := e.planSession(ctx, &other, &member)
		if isolated.dir == first.dir {
			t.Fatal("member history leaked across", change)
		}
		if isolated.release != nil {
			isolated.release()
		}
	}
	assignment := &assignmentContext{Assessment: &WorkAssessment{Class: "routine", Reason: "Continue the same specified page"}, Level: "senior"}
	prompt := promptPayload{assignment: assignment, dependencies: []dependencyOutcome{{TaskID: "new-dependency", Summary: "Current upstream contract"}}}
	text := newTurnPrompt(next, prompt, nil, "", &core.TaskControl{TaskID: next.ID}, continued.marker)
	for _, field := range []string{"New delegated assignment", nextParent.ID, next.ID, "Current upstream contract", `"work_class":"routine"`} {
		if !strings.Contains(text, field) {
			t.Fatal("continued worker is missing current identity/assignment/dependencies", field, text)
		}
	}
}

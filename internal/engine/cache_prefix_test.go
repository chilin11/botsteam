package engine

import (
	"context"
	"encoding/json"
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
	configureTestRoster(t, s)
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
		t.Fatal("members need a separate persisted Leader-turn/member session")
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
	os.WriteFile(filepath.Join(p1.dir, "history_"+p1.id+".jsonl"), []byte("{}"), 0o600)
	team, _ := e.teamMembers(ctx)
	prompt := promptPayload{instructions: []instructionSnapshot{{Path: "AGENTS.md", Content: "RULE"}}}
	teamSHA, rulesSHA := contextHashes(prompt, team)
	if err := p1.writeMarker(sessionMarker{TaskID: first.ID, TeamSHA: teamSHA, RulesSHA: rulesSHA}); err != nil {
		t.Fatal(err)
	}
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
	other.ProviderID = "another-provider"
	if p := e.planSession(ctx, second, &other); p.dir != p1.dir || p.kind != sessionNewTurn || p.id != p2.id {
		t.Fatal("switching provider/model must continue the same Bot conversation history")
	}
	direct := e.planSession(ctx, &core.Task{ID: "dm1", Channel: core.ChannelDirect, ProjectID: "proj_botsteam", Mode: core.ModeDirect}, front)
	if !strings.HasPrefix(filepath.Base(direct.dir), "d-") || direct.taskScope {
		t.Fatalf("direct chat session = %+v", direct)
	}
	if k1 := promptCacheKey(leader, "sys"); k1 != promptCacheKey(leader, "sys") || !strings.HasPrefix(k1, "bt-") || k1 == promptCacheKey(front, "sys") || k1 == promptCacheKey(leader, "other") {
		t.Fatal("cache key must be stable per member+model+system and differ otherwise")
	}
	// Finished task sessions go; an old directory with recent chat activity stays.
	taskDir := filepath.Join(dir, "t-"+first.ID)
	os.MkdirAll(taskDir, 0o700)
	old := time.Now().Add(-sessionRetention - time.Hour)
	os.Chtimes(p1.dir, old, old)
	e.pruneSessions(ctx)
	if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
		t.Fatal("finished task-scoped session must be pruned")
	}
	if _, err := os.Stat(p1.dir); err != nil {
		t.Fatal("recent chat history must survive an old directory mtime", err)
	}
}

func TestRunStatsExcludeEarlierTurns(t *testing.T) {
	e := &Engine{}
	e.baselines.Store("run1", piruntime.TokenCounts{Input: 100, CacheRead: 1000, Output: 50, Total: 1150})
	used, percent := 42000, 42.0
	contextUsage := &piruntime.ContextUsage{Tokens: &used, ContextWindow: 100000, Percent: &percent}
	got := e.runStats("run1", &piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 130, CacheRead: 1900, Output: 70, Total: 2100}, ContextUsage: contextUsage})
	if got.Tokens != (piruntime.TokenCounts{Input: 30, CacheRead: 900, Output: 20, Total: 950}) {
		t.Fatalf("per-run usage = %+v", got.Tokens)
	}
	if got.ContextUsage != contextUsage || *got.ContextUsage.Tokens != 42000 || *got.ContextUsage.Percent != 42 {
		t.Fatalf("whole-session context must never subtract the per-run baseline: %+v", got.ContextUsage)
	}
	if same := (&piruntime.SessionStats{Tokens: piruntime.TokenCounts{Input: 5}}); e.runStats("fresh", same) != same {
		t.Fatal("fresh runs report Pi stats unchanged")
	}
}

func TestMemberSessionReusesSameConfigurationAndIsolatesConcurrentWork(t *testing.T) {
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
	os.WriteFile(filepath.Join(first.dir, "history_"+first.id+".jsonl"), []byte("{}"), 0600)
	first.writeMarker(sessionMarker{TaskID: child.ID})
	next := &core.Task{ID: "member-two", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Continue existing page"}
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
		t.Fatal("same Bot's rework within one Leader round did not reuse its session")
	}
	for _, change := range []string{"project", "conversation", "member", "provider", "model", "system"} {
		other, member := *next, *emp
		switch change {
		case "project":
			other.ProjectID = "another-project"
		case "conversation":
			other.ConversationID = "another-conversation"
		case "member":
			member.ID = "another-bot"
		case "provider":
			member.ProviderID = "another-provider"
		case "model":
			member.ModelID = "another-model"
		case "system":
			member.Instructions += "\nChanged fixed role instructions."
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
	prompt := promptPayload{assignment: assignment, dependencies: []dependencyOutcome{{TaskID: "new-dependency", Reply: "Current upstream contract", ReplyMode: dependencyInline}}}
	text := newTurnPrompt(next, prompt, nil, "", &core.TaskControl{TaskID: next.ID}, continued.marker)
	for _, field := range []string{"New delegated assignment", parent.ID, next.ID, "Current upstream contract", `"work_class":"routine"`} {
		if !strings.Contains(text, field) {
			t.Fatal("continued worker is missing current identity/assignment/dependencies", field, text)
		}
	}
}

func TestLegacyMemberScopeFollowsParentWithoutSharingAcrossRoots(t *testing.T) {
	e := &Engine{opts: Options{SessionDir: t.TempDir()}}
	emp := &core.Employee{ID: "bot_designer", Role: "designer"}
	keys := func(id, parent string) [3]string {
		task := &core.Task{ID: id, ParentID: parent, ProjectID: "p"}
		plan := e.planSession(context.Background(), task, emp)
		defer plan.release()
		return [3]string{plan.dir, sessionAffinity(task, emp, "sys", plan, false, id), prefixStaggerKey(task, emp, "sys", "rules", false)}
	}
	a, sibling, other := keys("a", "one"), keys("b", "one"), keys("c", "two")
	for i := range a {
		if a[i] == "" || a[i] != sibling[i] || a[i] == other[i] {
			t.Fatalf("scope %d did not follow the parent: %q / %q / %q", i, a[i], sibling[i], other[i])
		}
	}
}

func TestPruneSessionsUsesLatestCheckpointAndHistoryActivity(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "prune.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: dir})
	defer e.Close(ctx)
	old := time.Now().Add(-sessionRetention - time.Hour)
	for _, tc := range []struct {
		name, marker     string
		freshJSONL, keep bool
	}{
		{"w-recent-marker", `{"updated_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`, false, true},
		{"ssh-w-recent-jsonl", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, true, true},
		{"c-main-idle", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, false, true},
		{"d-main-idle", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, false, true},
		{"ssh-c-main-idle", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, false, true},
		{"ssh-d-main-idle", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, false, true},
		{"w-idle", `{"updated_at":"` + old.UTC().Format(time.RFC3339) + `"}`, false, false},
		{"w-malformed", `{broken`, false, true},
		{"w-legacy", `{"task_id":"old-format"}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{markerFile: tc.marker, "history.jsonl": "{}\n"} {
				file := filepath.Join(path, name)
				if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				if name != "history.jsonl" || !tc.freshJSONL {
					if err := os.Chtimes(file, old, old); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			e.pruneSessions(ctx)
			_, err := os.Stat(path)
			if tc.keep && err != nil {
				t.Fatal("active or uncertain session deleted", err)
			}
			if !tc.keep && !os.IsNotExist(err) {
				t.Fatal("truly idle session retained", err)
			}
		})
	}
}

func TestNewTurnExplicitlyRevokesAllDeletedProjectRules(t *testing.T) {
	before := promptPayload{instructions: []instructionSnapshot{{Path: "AGENTS.md", Content: "OLD_RULE"}}}
	_, rulesSHA := contextHashes(before, nil)
	for _, parent := range []string{"", "leader-round"} {
		task := &core.Task{ID: "new", ParentID: parent, Title: "Current goal"}
		text := newTurnPrompt(task, promptPayload{}, nil, "", nil, sessionMarker{RulesSHA: rulesSHA})
		raw := strings.Split(strings.Split(text, "Task-local update (JSON):\n")[1], "\n\nTask goal:")[0]
		var update map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &update); err != nil {
			t.Fatal(err)
		}
		if string(update["project_instruction_snapshots"]) != "[]" {
			t.Fatalf("deleted rules were not explicitly cleared: %s", raw)
		}
		if !strings.Contains(text, "empty list revokes") || strings.Contains(text, "OLD_RULE") {
			t.Fatal("rule revocation instruction missing or stale rule reintroduced")
		}
		_, emptySHA := contextHashes(promptPayload{}, nil)
		next := newTurnPrompt(task, promptPayload{}, nil, "", nil, sessionMarker{RulesSHA: emptySHA})
		if strings.Contains(next, `"project_instruction_snapshots"`) {
			t.Fatal("unchanged empty rules should not be resent")
		}
	}
}

func TestSessionMarkerAtomicWriteReportsFailures(t *testing.T) {
	plan := sessionPlan{dir: filepath.Join(t.TempDir(), "private-history")}
	if err := plan.writeMarker(sessionMarker{TaskID: "first"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(plan.dir, markerFile)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("marker must be private", err)
	}
	if err := plan.writeMarker(sessionMarker{TaskID: "second"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	var marker sessionMarker
	if err != nil || json.Unmarshal(raw, &marker) != nil || marker.TaskID != "second" || marker.UpdatedAt == "" {
		t.Fatal("atomic marker replacement failed", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := plan.writeMarker(sessionMarker{TaskID: "third"}); err == nil {
		t.Fatal("marker write failure silently ignored")
	}
	files, err := os.ReadDir(plan.dir)
	if err != nil || len(files) != 1 || files[0].Name() != markerFile {
		t.Fatal("failed checkpoint left temporary files", err)
	}
}

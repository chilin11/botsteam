package engine

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestACPTaskBriefKeepsLiteralRequest(t *testing.T) {
	const browser = "/browser Open https://example.org and report its title"
	for _, tc := range []struct{ title, desc, want string }{
		{browser, browser, browser}, {"Only title", "", "Only title"},
		{"Short…", "Short title and a longer request", "Short title and a longer request"},
		{"Scope", "Task goal: inspect\n\n" + knowledgeHeader, "Scope\nTask goal: inspect\n\n" + strings.TrimSpace(knowledgeHeader)},
	} {
		if got := acpTaskBrief(&core.Task{Title: tc.title, Description: tc.desc}, nil); got != tc.want {
			t.Errorf("brief %q, want %q", got, tc.want)
		}
	}
}

func TestOnlyACPProviderSelectsACPBrowserTransport(t *testing.T) {
	selected := 0
	e := &Engine{opts: Options{ACPTransport: func(func(string) string) piruntime.TransportFactory {
		selected++
		return nil
	}}}
	emp := &core.Employee{ProviderID: "gemini", ModelID: "gemini-3.8-flash-low", Role: "researcher"}
	cfg := piruntime.Config{ProviderID: emp.ProviderID, ModelID: emp.ModelID, SystemPrompt: "ordinary Pi prompt"}
	e.applyACP(&cfg, emp, false)
	if selected != 0 || cfg.SystemPrompt != "ordinary Pi prompt" {
		t.Fatal("ordinary Gemini must keep its own tools and transport")
	}
	emp.ProviderID, cfg.ProviderID = core.ACPProviderID, core.ACPProviderID
	e.applyACP(&cfg, emp, false)
	if selected != 1 || !strings.Contains(cfg.SystemPrompt, acpWebPolicy) || !strings.Contains(cfg.SystemPrompt, acpProgressPolicy) {
		t.Fatal("Antigravity ACP did not select its browser transport")
	}
}

func TestACPBotStaysOutOfTeamWork(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", ACPTransport: func(func(string) string) piruntime.TransportFactory { return nil }})
	defer e.Close(ctx)
	for _, id := range []string{"bot_frontend", "bot_reviewer", "bot_leader"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.ProviderID, emp.ModelID, emp.Disabled = core.ACPProviderID, "gemini-x", false
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	members, err := e.teamMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.ID == "bot_frontend" || m.ID == "bot_reviewer" {
			t.Fatalf("Antigravity Bot %s visible to the Coordinator", m.ID)
		}
	}
	rows, _ := db.ListEmployees(ctx)
	if g := (delegationRoutes{}).selectGateMember(rows, "bot_reviewer"); g != nil {
		t.Fatal("Antigravity reviewer selected without an interactive coordinator grant")
	}
	if _, err = e.teamEmployee(ctx, "bot_frontend"); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("delegation target: %v", err)
	}
	if _, err = e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeLeader, Title: "team"}); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("Antigravity Coordinator in team mode: %v", err)
	}
	emp, _ := db.GetEmployee(ctx, "bot_frontend")
	for name, task := range map[string]*core.Task{
		"member":  {ParentID: "task_parent", Mode: core.ModeDirect},
		"review":  {Kind: core.TaskKindReview, Mode: core.ModeDirect},
		"leader":  {Mode: core.ModeLeader},
		"loop":    {Mode: core.ModeDirect, Loop: &core.LoopConfig{MaxRounds: 2}},
		"ssh":     {Mode: core.ModeDirect},
		"ok-chat": {Mode: core.ModeDirect},
	} {
		task.ID = "task"
		scope := context.WithValue(ctx, acpScopeKey{}, acpScope{task: task.ID})
		err := e.acpRunAllowed(scope, task, emp, name == "ssh")
		if (name == "ok-chat") != (err == nil) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestRemoteACPTransportRequiresBoundSocket(t *testing.T) {
	called := false
	e := &Engine{opts: Options{ACPTransport: func(func(string) string) piruntime.TransportFactory {
		return func(context.Context, piruntime.Config, io.Writer) (piruntime.ProcessTransport, error) {
			called = true
			return nil, nil
		}
	}}}
	cfg := piruntime.Config{}
	e.applyACP(&cfg, &core.Employee{ProviderID: core.ACPProviderID, Role: "researcher"}, true)
	if !strings.Contains(cfg.SystemPrompt, "ssh_read") || !strings.Contains(cfg.SystemPrompt, acpProgressPolicy) || !strings.Contains(cfg.SystemPrompt, acpBrief) || !strings.Contains(cfg.SystemPrompt, "AGENTS.md") || strings.Contains(cfg.SystemPrompt, acpWebPolicy) || strings.Contains(cfg.SystemPrompt, "local project") {
		t.Fatal(cfg.SystemPrompt)
	}
	if _, err := cfg.TransportFactory(context.Background(), cfg, io.Discard); err == nil || called {
		t.Fatal("unbound SSH ACP started")
	}
	cfg.ACPRemoteSocket = "/fixture/socket"
	if _, err := cfg.TransportFactory(context.Background(), cfg, io.Discard); err != nil || !called {
		t.Fatal("bound transport not reached", err)
	}
}

func TestSSHMCPPromptMatchesRoleTools(t *testing.T) {
	for _, group := range []string{"files", "shell"} {
		prompt := sshMCPPolicy(&core.Employee{ToolCapabilities: []string{group}})
		for _, tool := range []string{"ssh_list", "ssh_read", "ssh_grep", "ssh_find", "ssh_write", "ssh_edit", `expected_version="missing"`, "version from ssh_read"} {
			if strings.Contains(prompt, tool) != (group == "files") {
				t.Fatalf("%s: %s", group, prompt)
			}
		}
		if strings.Contains(prompt, "ssh_command") != (group == "shell") {
			t.Fatalf("%s: %s", group, prompt)
		}
		for _, limit := range []string{"SSH approvals", "do not grant credentials", "native local tools", "browser", "substitute local"} {
			if !strings.Contains(prompt, limit) {
				t.Fatalf("missing policy %q", limit)
			}
		}
	}
}

func TestACPPlanPayloadRejectsUnboundedLists(t *testing.T) {
	if p, ok := acpPlanPayload([]byte(`{"type":"botsteam_acp_plan","todos":[{"content":"a","status":"pending"}]}`)); !ok || p != `{"todos":[{"content":"a","status":"pending"}]}` {
		t.Fatal(p, ok)
	}
	for _, raw := range []string{`{}`, `{"todos":[{"content":"","status":"pending"}]}`, `{"todos":[{"content":"a","status":"done"}]}`, `{"todos":[{"content":"a","status":"pending","priority":"urgent"}]}`} {
		if _, ok := acpPlanPayload([]byte(raw)); ok {
			t.Fatal("accepted", raw)
		}
	}
}

func TestACPThresholdCompactionRequiresNativeResumeOfAnotherTask(t *testing.T) {
	resumed := &piruntime.EffectiveSettings{SessionID: "agy-existing", ACPResumed: true}
	for _, tc := range []struct {
		name  string
		kind  sessionKind
		prev  string
		state *piruntime.EffectiveSettings
		want  bool
	}{
		{"continued", sessionNewTurn, "previous", resumed, true},
		{"fresh", sessionFresh, "previous", resumed, false},
		{"reconstructed", sessionNewTurn, "previous", &piruntime.EffectiveSettings{SessionID: "agy-fresh"}, false},
		{"coordinator-resumes", sessionDelegated, "current", resumed, false},
		{"same-task-recovery", sessionNewTurn, "current", resumed, false},
		{"missing-checkpoint", sessionNewTurn, "", resumed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := sessionPlan{kind: tc.kind, marker: sessionMarker{TaskID: tc.prev}}
			if got := thresholdCompactionBoundary(plan, "current", true, tc.state); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

package acp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// User-enabled automatic account switching: a quota stop on the account in use
// moves to the next signed-in account, which then stays in use; the same task
// continues on the same Bot and model with an honest notice. Within one task
// no account is retried; when all have stopped the task fails normally (the
// Bot's model fallback, if any, would take over).
func TestEngineRotatesAntigravityAccountAfterQuota(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ACP task execution is Mac-only")
	}
	t.Run("local", func(t *testing.T) { testEngineAccountRotation(t, false, false) })
	t.Run("ssh", func(t *testing.T) { testEngineAccountRotation(t, true, false) })
	t.Run("isolated-run-after-selection-change", func(t *testing.T) { testEngineAccountRotation(t, false, true) })
}

func testEngineAccountRotation(t *testing.T, ssh, isolated bool) {
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(context.Background()), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := acp.NewManager(dir)
	setQuota := rotationRuntime(t, dir)
	acp.UseTestVault(m)
	m.RequireIsolatedAccounts()
	a, err := m.CreateAccount("A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.CreateAccount("B")
	if err != nil {
		t.Fatal(err)
	}
	for id, email := range map[string]string{a.ID: "a@example.com", b.ID: "b@example.com"} {
		d := filepath.Join(dir, "antigravity", "accounts", id)
		seedRotationSignIn(t, d, email)
		raw, _ := json.Marshal(map[string]any{"signed_in": true, "account": email, "models": []any{}, "checked_at": time.Now()})
		if err := os.WriteFile(filepath.Join(d, "probe.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	emp, err := s.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil {
		t.Fatal("seed Bot missing", err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Disabled = core.ACPProviderID, "gemini-b", "off", false
	if ssh {
		emp.ToolCapabilities = []string{"files"}
	}
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "work")
	if err = os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	project := &core.Project{ID: "agy_proj", Name: "agy", RootPath: root, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID, LeaderEmployeeID: "bot_leader"}
	opts := engine.Options{PiPath: "/nonexistent/pi", SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 3,
		ACPTransport: m.Factory, ACPBrowserMode: func() string { return "headless" },
		ACPRotateAccount: func(sessionDir, sessionID string, tried []string) (string, string, string, error) {
			r, err := m.RotateAfterLimit(sessionDir, sessionID, tried)
			return r.FromID, r.From, r.To, err
		},
		PrepareRun: func(context.Context, *core.Task, *core.Project, *core.Employee, string) (engine.RunSetup, error) {
			return engine.RunSetup{}, nil
		}}
	if isolated {
		opts.SessionDir = "" // same no-history transport mode as a read-only shard
		rotate := opts.ACPRotateAccount
		opts.ACPRotateAccount = func(dir, id string, tried []string) (string, string, string, error) {
			// Select B after the first run used A but before the manager handles its limit.
			if len(tried) == 0 {
				if err := m.SelectAccount(b.ID); err != nil {
					return "", "", "", err
				}
			}
			return rotate(dir, id, tried)
		}
	}
	if ssh {
		configureRotationSSH(project, &opts, m)
	}
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	eng := engine.NewEngine(s, opts)
	defer eng.Close(context.Background())
	run := func(text string) (*core.Task, []string) {
		t.Helper()
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: text, Description: text})
		if err != nil {
			t.Fatal(err)
		}
		for {
			row, err := s.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if store.Terminal(row.Status) {
				events, _ := s.ListEvents(ctx, task.ID, 0, 500)
				var switches []string
				for _, e := range events {
					if e.Type == "acp_account_switch" {
						switches = append(switches, e.Payload)
					}
				}
				return row, switches
			}
			if ctx.Err() != nil {
				t.Fatal("task did not finish")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	reply := func(id string) string {
		events, _ := s.ListEvents(ctx, id, 0, 500)
		for _, e := range events {
			if e.Type == "task_completed" {
				var p struct{ Reply string }
				json.Unmarshal([]byte(e.Payload), &p)
				return p.Reply
			}
		}
		return ""
	}
	if isolated {
		if err := m.SetAutoRotate(true); err != nil {
			t.Fatal(err)
		}
		setQuota(a.ID)
		row, switches := run("Check the isolated result")
		if row.Status != core.TaskCompleted || len(switches) != 1 || !strings.Contains(switches[0], `"from":"a@example.com"`) || !strings.Contains(switches[0], `"to":"b@example.com"`) {
			t.Fatalf("lost the isolated run's account: %s, switches=%v", row.Status, switches)
		}
		if _, err := os.Stat(filepath.Join(dir, "sessions")); !os.IsNotExist(err) {
			t.Fatalf("isolated run created a session directory: %v", err)
		}
		return
	}
	// Switching off: A stops on quota and nothing switches.
	setQuota(a.ID)
	row, switches := run("first task")
	if row.Status != core.TaskFailed || len(switches) != 0 {
		t.Fatalf("switch while disabled: %s %v", row.Status, switches)
	}
	if _, active, _ := m.AccountSummaries(); active != a.ID {
		t.Fatal("account changed while switching is off")
	}

	// Switching on: A stops again, B continues the same task and stays in use.
	if err = m.SetAutoRotate(true); err != nil {
		t.Fatal(err)
	}
	row, switches = run("Run the tests please")
	if row.Status != core.TaskCompleted || len(switches) != 1 || !strings.Contains(switches[0], `"to":"b@example.com"`) || !strings.Contains(switches[0], `"from":"a@example.com"`) {
		t.Fatalf("rotation: %s %q %v", row.Status, row.ResultSummary, switches)
	}
	if _, active, _ := m.AccountSummaries(); active != b.ID {
		t.Fatalf("active account %s, want B", active)
	}
	// The fake echoes exactly what reached agy: the instruction first, then the
	// task, with no account and no stop reason.
	got := reply(row.ID)
	instruction, task := strings.Index(got, "check the current project structure"), strings.Index(got, "Run the tests please")
	if instruction < 0 || task < 0 || instruction > task || strings.Contains(got, "@example.com") || strings.Contains(got, "quota") {
		t.Fatalf("new account did not get the instruction first and the task: %q", got)
	}
	if ssh {
		if !strings.Contains(got, "Done:  | SSH workspace task:") { // fake's native command request got no grant
			t.Fatalf("B did not retain SSH-only permissions: %s", got)
		}
		aSocket := assertSSHRotationSession(t, dir, "a@example.com", "session_new")
		bSocket := assertSSHRotationSession(t, dir, "b@example.com", "session_new")
		if aSocket == bSocket {
			t.Fatal("rotated account reused the first account's SSH binding")
		}
		row, switches = run("Continue on this project")
		if row.Status != core.TaskCompleted || len(switches) != 0 {
			t.Fatalf("follow-up: %s %s %v", row.Status, row.ResultSummary, switches)
		}
		if assertSSHRotationSession(t, dir, "b@example.com", "session_resume") == bSocket {
			t.Fatal("resumed native session reused its previous SSH binding")
		}
	}

	// Every account stops: B -> A once (wrap-around), A is not retried after
	// B in the same task, so the task then fails normally.
	setQuota("/accounts/")
	row, switches = run("third task")
	if row.Status != core.TaskFailed || len(switches) != 1 || !strings.Contains(switches[0], `"to":"a@example.com"`) {
		t.Fatalf("all accounts stopped: %s %v", row.Status, switches)
	}
	if _, active, _ := m.AccountSummaries(); active != a.ID {
		t.Fatal("the last account switched to stays in use")
	}
}

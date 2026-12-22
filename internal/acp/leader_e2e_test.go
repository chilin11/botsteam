package acp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Real SQLite, engine scheduler, ACP manager/bridge and API coordinator host.
// Both employees execute as subprocesses. Only agy's model behavior and the
// loopback provider are scripted; the harness never creates child tasks.
func TestACPLeaderYieldsAndResumesWithMemberDelivery(t *testing.T) {
	for _, outcome := range []core.TaskStatus{core.TaskCompleted, core.TaskFailed, core.TaskCancelled} {
		t.Run(string(outcome), func(t *testing.T) { testACPLeaderMemberOutcome(t, outcome, false) })
	}
}

func TestACPLeaderRejectsLocalGateAndSupportsExplicitReadOnlyMember(t *testing.T) {
	testACPLeaderMemberOutcome(t, core.TaskCompleted, true)
}

func testACPLeaderMemberOutcome(t *testing.T, outcome core.TaskStatus, review bool) {
	if runtime.GOOS != "darwin" {
		t.Skip("interactive ACP execution requires a Mac host")
	}
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(context.Background()), 35*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("PATH", dir) // no browser, npm installs or external model needed
	gate := filepath.Join(dir, "release-member")
	defer os.WriteFile(gate, nil, 0600)
	var upstreamRequests atomic.Int32
	preparing, proceed := make(chan struct{}), make(chan struct{})
	var piPath, extension, agentDir, bridgeURL string
	if outcome == core.TaskFailed {
		piPath, _ = filepath.Abs("../../resources/pi-engine/pi")
		extension, _ = filepath.Abs("../../resources/extensions/control-entry.ts")
		if _, err := os.Stat(piPath); os.IsNotExist(err) {
			t.Skip("bundled Pi unavailable")
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/model-observation" { // private fixture bridge, no production account
				fmt.Fprint(w, `{"ok":true}`)
				return
			}
			if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-key" {
				t.Error("unexpected model request")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			upstreamRequests.Add(1)
			if _, err := os.Stat(filepath.Join(dir, "leader-exited")); err != nil {
				t.Error("Pi worker reached the provider before coordinator yielded", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "member-started"), nil, 0600); err != nil {
				t.Error(err)
			}
			for r.Context().Err() == nil && ctx.Err() == nil {
				if _, err := os.Stat(gate); err == nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"type":"error","error":{"type":"rate_limit_error","message":"All credentials for model claude-fixture are cooling down (last error: rate_limit_error: Account rate limit) (reset after 32m55s)"}}`)
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}))
		t.Cleanup(upstream.Close)
		bridgeURL = upstream.URL
		agentDir = t.TempDir()
		models := fmt.Sprintf(`{"providers":{"gateway-fixture":{"api":"anthropic-messages","baseUrl":%q,"apiKey":"fixture-key","models":[{"id":"claude-fixture","input":["text"],"contextWindow":32768,"maxTokens":1024}]}}}`, upstream.URL)
		if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(models), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := &core.Project{ID: "team", Name: "Project", RootPath: t.TempDir(), Mode: core.ModeLeader, LeaderEmployeeID: "bot_leader"}
	ids := []string{p.LeaderEmployeeID, "bot_researcher"}
	if review {
		ids = append(ids, "bot_reviewer")
		t.Setenv(leaderReviewEnv, "1")
	}
	for _, id := range ids {
		emp, err := db.GetEmployee(ctx, id)
		if err != nil || emp == nil {
			t.Fatal(id, err)
		}
		emp.ProviderID, emp.ModelID, emp.Disabled, emp.ThinkingLevel = core.ACPProviderID, "gemini-b", false, "off"
		if id == "bot_researcher" && outcome == core.TaskFailed {
			emp.ProviderID, emp.ModelID = "gateway-fixture", "claude-fixture"
		}
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	m := acp.NewManager(dir)
	acp.SetTestCommand(m, func(...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestACPLeaderAgentProcess$")
		cmd.Env = append(os.Environ(), leaderFixtureEnv+"="+dir, leaderOutcomeEnv+"="+string(outcome))
		return cmd
	})
	var srv *api.Server
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agentDir, SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 1, ACPTransport: m.Factory,
		PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
			if emp.ProviderID == "gateway-fixture" {
				// Steer the parked Leader before Pi becomes a live fanout recipient.
				// A queued Pi follow-up would be a second prompt, not a 429 retry.
				close(preparing)
				select {
				case <-proceed:
				case <-ctx.Done():
					return engine.RunSetup{}, ctx.Err()
				}
				return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridgeURL, "BOTSTEAM_RUN_TOKEN": "fixture-run", "ANTHROPIC_API_KEY": "", "ANTHROPIC_BASE_URL": "", "CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": ""}}, nil
			}
			return srv.PrepareLocalACPRun(ctx, task, p, emp, runID)
		},
	})
	defer eng.Close(context.Background())
	srv = api.NewServer(db, eng, nil, dir)
	root, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Review the project manifest", Description: "Review the project manifest with the researcher."})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(label string, ready func(*core.Task) bool) *core.Task {
		// A real transport classifies provider errors; keep fixture diagnostics
		// available to the test without changing those model-facing messages.
		t.Helper()
		for ctx.Err() == nil {
			if diag, err := os.ReadFile(filepath.Join(dir, "fixture-error")); err == nil {
				t.Fatalf("%s: fake agy: %s", label, diag)
			}
			state, err := db.GetTask(ctx, root.ID)
			if err != nil || state == nil {
				t.Fatal(root.ID, err)
			}
			eng.TaskView(state)
			if ready(state) {
				return state
			}
			if store.Terminal(state.Status) {
				t.Fatalf("%s: root %s: %s", label, state.Status, state.ResultSummary)
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("%s: %v", label, ctx.Err())
		return nil
	}
	parked := wait("member takes the only slot", func(t *core.Task) bool {
		if outcome == core.TaskFailed {
			select {
			case <-preparing:
				return t.Phase == "waiting_children"
			default:
				return false
			}
		}
		_, err := os.Stat(filepath.Join(dir, "member-started"))
		return err == nil && t.Phase == "waiting_children"
	})
	if _, err = os.Stat(filepath.Join(dir, "leader-exited")); err != nil {
		t.Fatalf("worker ran before first Leader subprocess exited: %v", err)
	}
	supplement := core.NewID("supplement")
	receipt, err := eng.SteerTask(ctx, root.ID, engine.SteerRequest{ExpectedRunID: parked.RunID, Message: supplement})
	if err != nil || receipt == nil || receipt.Status != "queued" {
		t.Fatalf("steer while parked: %+v, %v", receipt, err)
	}
	if outcome == core.TaskFailed {
		close(proceed)
		wait("Pi worker reaches provider", func(t *core.Task) bool {
			_, err := os.Stat(filepath.Join(dir, "member-started"))
			return err == nil && t.Phase == "waiting_children"
		})
	}
	if outcome == core.TaskCancelled {
		children, err := db.ListSubtasks(ctx, root.ID)
		if err != nil || len(children) != 1 {
			t.Fatal(children, err)
		}
		stopped, err := eng.InterruptTask(ctx, children[0].ID, engine.InterruptRequest{})
		if err != nil || stopped.Status != core.TaskCancelled {
			t.Fatalf("stop child: %+v %v", stopped, err)
		}
	}
	if err = os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("same root completes", func(t *core.Task) bool { return t.Status == core.TaskCompleted })
	children, err := db.ListSubtasks(ctx, root.ID)
	wantChildren := 1
	if review {
		wantChildren++
	}
	if err != nil || len(children) != wantChildren {
		t.Fatalf("root children=%+v, err=%v", children, err)
	}
	child := children[0]
	if review {
		gate := children[1]
		if gate.AssignedEmployeeID != "bot_reviewer" {
			child, gate = gate, child
		}
		reply, err := db.GetTaskFinalReply(ctx, gate.ID)
		if err != nil || gate.Kind != "" || gate.AssignedEmployeeID != "bot_reviewer" || !gate.ReadOnly || gate.Status != core.TaskCompleted || len(gate.DependencyTaskIDs) != 1 || gate.DependencyTaskIDs[0] != child.ID || reply == nil || reply.Text != reviewFixtureReply {
			t.Fatalf("explicit read-only member did not run after implementation: %+v, reply=%+v, err=%v", gate, reply, err)
		}
		events, err := db.ListEvents(ctx, gate.ID, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type == "dependency_reply_page" {
				t.Fatal("ACP reviewer should not need pagination")
			}
		}
	}
	if child.ParentID != root.ID || child.AssignedEmployeeID != "bot_researcher" || child.Status != outcome {
		t.Fatalf("unexpected worker outcome: %+v", child)
	}
	memberReply, err := db.GetTaskFinalReply(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	var want string
	switch outcome {
	case core.TaskCompleted:
		if memberReply == nil || memberReply.Text == "" {
			t.Fatal("missing persisted member reply")
		}
		first, _, _ := strings.Cut(memberReply.Text, "\n")
		want = "Integrated " + first + " with " + supplement
	case core.TaskFailed:
		if memberReply != nil || upstreamRequests.Load() != 1 || !strings.Contains(child.ResultSummary, "cooling down beyond the retry window") {
			t.Fatalf("bad fast-failure settlement: reply=%+v, requests=%d, summary=%s", memberReply, upstreamRequests.Load(), child.ResultSummary)
		}
		want = "Took over " + child.ID + " with " + supplement
	case core.TaskCancelled:
		want = "Respected user stop with " + supplement
	}
	final, err := db.GetTaskFinalReply(ctx, root.ID)
	if err != nil || final == nil || final.Text != want {
		t.Fatalf("root reply %+v, want %q, err=%v", final, want, err)
	}
	// Evidence of distinct attempts and single completion, not just deduped task IDs.
	for id, wantRuns := range map[string]int{root.ID: 2, child.ID: 1} {
		wantEvent := "task_completed"
		if id == child.ID {
			wantEvent = "task_" + string(outcome)
		}
		events, err := db.ListEvents(ctx, id, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		runs := map[string]bool{}
		settled := 0
		for _, ev := range events {
			switch ev.Type {
			case "run_starting":
				runs[ev.RunID] = true
			case wantEvent:
				settled++
			case "auto_retry_start":
				t.Fatalf("unexpected native retry: %s", ev.Payload)
			}
		}
		if len(runs) != wantRuns || settled != 1 {
			t.Fatalf("%s: runs=%v settlements=%d", id, runs, settled)
		}
	}
	steer, err := db.GetSteer(ctx, receipt.ID)
	if err != nil || steer == nil || steer.Status != "delivered" || steer.RunID == "" || steer.RunID == parked.RunID || steer.TaskID != root.ID {
		t.Fatalf("missing resumed-run steer confirmation: %+v %v", steer, err)
	}
}

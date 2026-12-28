//go:build darwin || linux

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func firstFixture(t *testing.T) (*Engine, *store.Store, string) {
	t.Helper()
	return firstFixtureWithReads(t, nil)
}

func firstFixtureWithReads(t *testing.T, received *atomic.Int32) (*Engine, *store.Store, string) {
	t.Helper()
	pi, err := filepath.Abs("../../resources/pi-engine/pi")
	boundOK(t, err)
	if _, err = os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	ext, err := filepath.Abs("../../resources/extensions/control-entry.ts")
	boundOK(t, err)
	var eng *Engine
	var db *store.Store
	var planning atomic.Pointer[context.Context]
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if current := planning.Load(); current != nil {
			ctx := *current
			marker := ctx.Value(planningKey{}).(planningRun)
			var body struct {
				Tools []struct{ Function struct{ Name string } }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			delegate := false
			for _, tool := range body.Tools {
				if !PlanningTool(tool.Function.Name) {
					t.Error("unsafe planning tool", tool.Function.Name)
				}
				delegate = delegate || tool.Function.Name == "delegate_tasks"
			}
			if !delegate {
				t.Error("delegation tool missing")
			}
			plan := samplePlan()
			if received != nil {
				plan.SharedContext = "Reuse contract.go:40"
				for _, ev := range []struct{ kind, body string }{
					{"tool_execution_start", `{"toolName":"read","toolCallId":"loc","args":{"path":"contract.go","offset":"20","limit":"70"}}`},
					{"tool_execution_end", `{"toolName":"read","toolCallId":"loc"}`},
				} {
					if _, err := db.RecordEvent(ctx, marker.root, marker.run, ev.kind, ev.body); err != nil {
						t.Error(err)
					}
				}
			}
			raw, _ := json.Marshal(plan)
			if _, err := eng.RuntimeTool(ctx, marker.root, "delegate_tasks", raw); err != nil {
				t.Error(err)
			}
		} else if received != nil {
			var req struct {
				Messages []struct {
					Role    string
					Content json.RawMessage
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			for _, m := range req.Messages {
				if m.Role == "user" && strings.Contains(string(m.Content), "Reuse contract.go:40") && strings.Contains(string(m.Content), "suggested_read_batch") && strings.Contains(string(m.Content), "[[28,52]]") {
					received.Add(1)
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"offline-model","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":null}]}

data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"offline-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`)
	}))
	t.Cleanup(model.Close)
	eng, db = offlineEngine(t, func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, id string) (RunSetup, error) {
		if _, ok := ctx.Value(planningKey{}).(planningRun); !ok {
			return RunSetup{}, nil
		}
		if !task.ReadOnly {
			return RunSetup{}, errors.New("missing read-only")
		}
		planning.Store(&ctx)
		bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var proof struct {
				Challenge string
				Tools     []string
			}
			if r.URL.Path != "/planning-ready" || json.NewDecoder(r.Body).Decode(&proof) != nil || !ConfirmPlanningReady(ctx, proof.Challenge, proof.Tools) {
				http.Error(w, "invalid receipt", 403)
				return
			}
			fmt.Fprint(w, `{"ready":true}`)
		}))
		return RunSetup{ExtensionPath: ext, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "offline", "PI_OFFLINE": "1"}, Cleanup: func() { planning.Store(nil); bridge.Close() }}, nil
	})
	eng.opts.PiPath = pi
	boundOK(t, os.MkdirAll(eng.opts.AgentDir, 0700))
	models := fmt.Sprintf(`{"providers":{"offline":{"api":"openai-completions","baseUrl":"%s/v1","apiKey":"fixture","models":[{"id":"offline-model","input":["text"],"contextWindow":128000,"maxTokens":2048}]}}}`, model.URL)
	boundOK(t, os.WriteFile(filepath.Join(eng.opts.AgentDir, "models.json"), []byte(models), 0600))
	p, err := db.GetProject(t.Context(), "proj_botsteam")
	boundOK(t, err)
	p.RootPath = t.TempDir()
	boundOK(t, db.UpsertProject(t.Context(), p))
	boundOK(t, exec.Command("git", "init", "-q", p.RootPath).Run())
	return eng, db, p.RootPath
}
func awaitDraft(t *testing.T, s *store.Store, id string, rev int) store.Draft {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		ds, err := s.Drafts(t.Context(), id)
		boundOK(t, err)
		if len(ds) > 0 && ds[0].State == "awaiting_confirmation" && ds[0].Revision == rev {
			return ds[0]
		}
		task, err := s.GetTask(t.Context(), id)
		boundOK(t, err)
		if store.Terminal(task.Status) {
			run, _ := s.GetLatestRunByTask(t.Context(), id)
			t.Fatalf("plan failed: %s %+v", task.ResultSummary, run.ErrorMessage)
		}
	}
	t.Fatal("proposal timed out")
	return store.Draft{}
}
func firstRequest() SubmitTaskRequest {
	return SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeLeader, Title: "Plan only", PlanFirst: true}
}
func decision(d store.Draft, action, id string) store.PlanDecision {
	return store.PlanDecision{ID: d.ID, Revision: d.Revision, Digest: d.Digest, Action: action, RequestID: strings.Repeat(id, 32)}
}
func TestPlanFirstLifecycle(t *testing.T) {
	for _, action := range []string{"approve", "cancel", "revise", "stop", "stale"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			e, s, root := firstFixture(t)
			task, err := e.SubmitTask(ctx, firstRequest())
			boundOK(t, err)
			d := awaitDraft(t, s, task.ID, 1)
			children, err := s.ListSubtasks(ctx, d.Root)
			boundOK(t, err)
			plans, err := s.TaskPlans(ctx, d.Root)
			boundOK(t, err)
			refs, err := exec.Command("git", "-C", root, "for-each-ref").Output()
			boundOK(t, err)
			if len(children) != 0 || len(plans) != 0 || len(refs) != 0 || strings.Contains(string(d.Preview), `"task_id"`) {
				t.Fatal("early publication", d)
			}
			if _, err = e.DelegateSubtask(ctx, d.Root, "bot_frontend", "bypass", "write", nil); err == nil {
				t.Fatal("bypassed confirmation")
			}
			boundOK(t, s.RecoverInterruptedRuns(ctx))
			d = awaitDraft(t, s, d.Root, 1)
			x := decision(d, action, "a")
			switch action {
			case "approve":
				results := make(chan *store.PlanResponse, 2)
				for range 2 {
					go func() {
						out, err := e.DecidePlan(ctx, d.Root, x)
						if err != nil {
							t.Error(err)
						}
						results <- out
					}()
				}
				a, b := <-results, <-results
				if a == nil || b == nil || string(a.Receipt) != string(b.Receipt) || a.State != "approved" {
					t.Fatal(a, b)
				}
				if settled := awaitTask(t, s, d.Root); settled.Status != core.TaskCompleted {
					t.Fatal(settled)
				}
				children, err = s.ListSubtasks(ctx, d.Root)
				boundOK(t, err)
				if len(children) != 2 {
					t.Fatal(children)
				}
				items, err := e.PhaseTimings(ctx, d.Root, time.Now())
				boundOK(t, err)
				if len(items) != 2 || !items[0].Complete || !items[1].Complete {
					t.Fatal(items)
				}
				return
			case "stop":
				_, err = e.InterruptTask(ctx, d.Root, InterruptRequest{})
				boundOK(t, err)
			case "stale":
				emp, err := s.GetEmployee(ctx, "bot_frontend")
				boundOK(t, err)
				emp.Disabled = true
				boundOK(t, s.UpsertEmployee(ctx, emp))
				if _, err = e.DecidePlan(ctx, d.Root, decision(d, "approve", "c")); !errors.Is(err, store.ErrPlanStale) {
					t.Fatal(err)
				}
				return
			case "revise":
				x.Comments = []store.PlanComment{{Key: "page", Text: "先验证输入🙂"}}
				out, err := e.DecidePlan(ctx, d.Root, x)
				boundOK(t, err)
				if out.Next != 2 {
					t.Fatal(out)
				}
				next := awaitDraft(t, s, d.Root, 2)
				if next.ID == d.ID {
					t.Fatal("reused draft")
				}
				history, err := s.Drafts(ctx, d.Root)
				boundOK(t, err)
				if history[1].State != "superseded" || history[1].Comments[0] != x.Comments[0] {
					t.Fatal(history)
				}
				if _, err = e.DecidePlan(ctx, d.Root, decision(d, "approve", "b")); !errors.Is(err, store.ErrPlanRevision) {
					t.Fatal(err)
				}
				_, err = e.DecidePlan(ctx, d.Root, decision(next, "cancel", "d"))
				boundOK(t, err)
			case "cancel":
				_, err = e.DecidePlan(ctx, d.Root, x)
				boundOK(t, err)
				x.Action = "approve"
				if _, err = e.DecidePlan(ctx, d.Root, x); !errors.Is(err, store.ErrPlanConflict) {
					t.Fatal(err)
				}
			}
			children, err = s.ListSubtasks(ctx, d.Root)
			boundOK(t, err)
			if len(children) != 0 || awaitTask(t, s, d.Root).Status != core.TaskCancelled {
				t.Fatal(children)
			}
			if _, err = e.DecidePlan(ctx, d.Root, decision(d, "approve", "f")); !errors.Is(err, store.ErrPlanRevision) {
				t.Fatal(err)
			}
		})
	}
}
func TestPlanFirstAdmission(t *testing.T) {
	ctx := t.Context()
	e, s, _ := firstFixture(t)
	r := firstRequest()
	r.Loop = &core.LoopConfig{}
	if _, err := e.SubmitTask(ctx, r); !errors.Is(err, errPlanMode) {
		t.Fatal(err)
	}
	r = firstRequest()
	r.Mode = core.ModeDirect
	if _, err := e.SubmitTask(ctx, r); !errors.Is(err, errPlanTeam) {
		t.Fatal(err)
	}
	r = firstRequest()
	conv, err := s.CreateConversation(ctx, r.ProjectID, "plan")
	boundOK(t, err)
	_, err = s.UpdateConversationModel(ctx, conv.ID, r.ProjectID, "bot_leader", 0, &core.ModelSelection{ProviderID: core.ACPProviderID, ModelID: "gemini", ThinkingLevel: "high"})
	boundOK(t, err)
	for _, id := range []string{conv.ID, ""} {
		r.ConversationID = id
		if _, err = e.SubmitTask(ctx, r); !errors.Is(err, store.ErrPlanACP) {
			t.Fatal(err)
		}
	}
	tasks, err := s.ListTasksByProject(ctx, r.ProjectID)
	boundOK(t, err)
	if len(tasks) > 0 {
		t.Fatal(tasks)
	}
}

func TestPlanFirstRestart(t *testing.T) {
	ctx := t.Context()
	var received atomic.Int32
	e, s, _ := firstFixtureWithReads(t, &received)
	task, err := e.SubmitTask(ctx, firstRequest())
	boundOK(t, err)
	d := awaitDraft(t, s, task.ID, 1)
	opts := e.opts
	dbPath := filepath.Join(filepath.Dir(opts.AgentDir), "state.db")
	boundOK(t, e.Close(ctx))
	db, err := store.Open(dbPath)
	boundOK(t, err)
	restarted := NewEngine(db, opts)
	defer restarted.Close(context.Background())
	if restarted.initErr != nil {
		t.Fatal(restarted.initErr)
	}
	pending, err := db.PendingPlans(ctx)
	boundOK(t, err)
	if pending[d.ID] != task.ID {
		t.Fatal(pending)
	}
	if runs, jobs, _ := restarted.RuntimeActivity(); runs != 0 || jobs != 0 {
		t.Fatal(runs, jobs)
	}
	if got := awaitDraft(t, db, task.ID, 1); got.Digest != d.Digest {
		t.Fatal(got)
	}
	if events, err := db.ApprovedPlanReads(ctx, d); err != nil || len(events) != 0 {
		t.Fatal("unapproved reads", err)
	}
	_, err = restarted.DecidePlan(ctx, d.Root, decision(d, "approve", "a"))
	boundOK(t, err)
	if final := awaitTask(t, db, d.Root); final.Status != core.TaskCompleted {
		t.Fatal(final)
	}
	if received.Load() != 2 {
		t.Fatalf("approved read windows delivered to %d members", received.Load())
	}
	d.Run = "not-the-approved-run"
	if events, err := db.ApprovedPlanReads(ctx, d); err != nil || len(events) != 0 {
		t.Fatal("wrong Run accepted", err)
	}
}

func TestPlanFirstConcurrentDecisions(t *testing.T) {
	ctx := t.Context()
	e, s, _ := firstFixture(t)
	task, err := e.SubmitTask(ctx, firstRequest())
	boundOK(t, err)
	d := awaitDraft(t, s, task.ID, 1)
	results := make(chan string, 3)
	start := make(chan struct{})
	for action, key := range map[string]string{"approve": "a", "revise": "b", "cancel": "c"} {
		go func() {
			x := decision(d, action, key)
			if action == "revise" {
				x.Comments = []store.PlanComment{{Key: "page", Text: "先冻结契约"}}
			}
			<-start
			_, err := e.DecidePlan(ctx, d.Root, x)
			if err == nil {
				results <- action
				return
			}
			if !errors.Is(err, store.ErrPlanRevision) {
				t.Error(err)
			}
			results <- ""
		}()
	}
	close(start)
	winner := ""
	for range 3 {
		if action := <-results; action != "" {
			if winner != "" {
				t.Fatal("two decisions")
			}
			winner = action
		}
	}
	if winner == "" {
		t.Fatal("no decision")
	}
	if winner == "revise" {
		next := awaitDraft(t, s, d.Root, 2)
		_, err = e.DecidePlan(ctx, d.Root, decision(next, "cancel", "d"))
		boundOK(t, err)
	}
	awaitTask(t, s, d.Root)
	children, err := s.ListSubtasks(ctx, d.Root)
	boundOK(t, err)
	if winner == "approve" && len(children) != 2 || winner != "approve" && len(children) != 0 {
		t.Fatal(winner, children)
	}
}

func TestPlanFirstMissingControlStopsBeforePrompt(t *testing.T) {
	e, s, _ := firstFixture(t)
	ctx := t.Context()
	ext := filepath.Join(t.TempDir(), "inactive.ts")
	boundOK(t, os.WriteFile(ext, []byte(`export default function(pi: any) { pi.on("session_start", () => {}); }`), 0600))
	prepare := e.opts.PrepareRun
	var cleaned atomic.Bool
	e.opts.PrepareRun = func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, id string) (RunSetup, error) {
		setup, err := prepare(ctx, task, p, emp, id)
		setup.ExtensionPath = ext
		cleanup := setup.Cleanup
		setup.Cleanup = func() { cleanup(); cleaned.Store(true) }
		return setup, err
	}
	task, err := e.SubmitTask(ctx, firstRequest())
	boundOK(t, err)
	if awaitTask(t, s, task.ID).Status != core.TaskFailed {
		t.Fatal("unsafe run accepted")
	}
	run, err := s.GetLatestRunByTask(ctx, task.ID)
	boundOK(t, err)
	sent, err := s.TaskSentPrompt(ctx, task.ID)
	boundOK(t, err)
	if sent || !cleaned.Load() || !strings.Contains(run.ErrorMessage, "plan_first_readonly_unavailable") || e.ActiveCount() != 0 {
		t.Fatalf("sent=%v cleaned=%v failure=%s", sent, cleaned.Load(), run.ErrorMessage)
	}
}

func TestPlanFirstDirectoryDrift(t *testing.T) {
	for _, alias := range []bool{false, true} {
		t.Run(fmt.Sprintf("symlink=%v", alias), func(t *testing.T) {
			e, s, root := firstFixture(t)
			ctx := t.Context()
			if alias {
				path := filepath.Join(t.TempDir(), "link")
				boundOK(t, os.Symlink(root, path))
				p, err := s.GetProject(ctx, firstRequest().ProjectID)
				boundOK(t, err)
				p.RootPath = path
				boundOK(t, s.UpsertProject(ctx, p))
				root = path
			}
			task, err := e.SubmitTask(ctx, firstRequest())
			boundOK(t, err)
			d := awaitDraft(t, s, task.ID, 1)
			var b store.PlanBinding
			boundOK(t, json.Unmarshal([]byte(d.Binding), &b))
			if b.Directory.Path == "" || b.Directory.Inode == 0 {
				t.Fatal("missing directory identity")
			}
			if alias {
				boundOK(t, os.Remove(root))
				boundOK(t, os.Symlink(t.TempDir(), root))
			} else {
				boundOK(t, os.Rename(root, filepath.Join(t.TempDir(), "previous")))
				boundOK(t, os.Mkdir(root, 0700))
			}
			if _, err = e.DecidePlan(ctx, task.ID, decision(d, "approve", "d")); !errors.Is(err, store.ErrPlanStale) {
				t.Fatal(err)
			}
			children, err := s.ListSubtasks(ctx, task.ID)
			boundOK(t, err)
			if len(children) != 0 {
				t.Fatal(children)
			}
			entries, err := os.ReadDir(root)
			boundOK(t, err)
			if len(entries) != 0 {
				t.Fatal(entries)
			}
		})
	}
}
func TestPlanFirstOversizedReceipt(t *testing.T) {
	e, s, root, j := planFixture(t)
	ctx := t.Context()
	e.mu.Lock()
	j.planning = 1
	j.runID = "run"
	e.mu.Unlock()
	proof := newPlanningProof()
	ctx = context.WithValue(ctx, planningKey{}, planningRun{root: root.ID, run: j.runID, revision: 1, proof: proof})
	if ConfirmPlanningReady(ctx, "wrong", []string{"delegate_tasks", "team_list"}) || ConfirmPlanningReady(ctx, proof.challenge, []string{"delegate_tasks", "team_list", "bash"}) {
		t.Fatal("invalid readiness")
	}
	if !ConfirmPlanningReady(ctx, proof.challenge, []string{"delegate_tasks", "team_list"}) {
		t.Fatal("no receipt")
	}
	plan := DelegationPlan{ID: "large", Summary: "many paths"}
	for i := range 8 {
		work := PlannedWork{Key: fmt.Sprint(i), EmployeeID: "bot_frontend", Title: fmt.Sprint(i), Description: "work", Acceptance: "test"}
		for k := range 32 {
			work.OwnedPaths = append(work.OwnedPaths, fmt.Sprintf("%d/%02d/%s", i, k, strings.Repeat("x", 251)))
		}
		plan.Tasks = append(plan.Tasks, work)
	}
	raw, err := json.Marshal(plan)
	boundOK(t, err)
	if _, err = e.RuntimeTool(ctx, root.ID, "delegate_tasks", raw); err == nil || !strings.Contains(err.Error(), "plan_receipt_too_large") {
		t.Fatal(err)
	}
	pending, err := s.PendingPlans(ctx)
	boundOK(t, err)
	if len(pending) != 0 || len(j.yield) != 0 {
		t.Fatal(pending)
	}
}
func TestPhaseTimingPiToACP(t *testing.T) {
	ctx := t.Context()
	e, s, _, _ := fallbackFixture(t, "offline-model", `429 {"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
	p, err := s.GetProject(ctx, "proj_botsteam")
	boundOK(t, err)
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	boundOK(t, err)
	emp.FallbackProviderID = core.ACPProviderID
	emp.FallbackModelID = "gemini"
	boundOK(t, s.UpsertEmployee(ctx, emp))
	parent := &core.Task{ID: "root", ProjectID: p.ID, AssignedEmployeeID: p.LeaderEmployeeID, Mode: core.ModeLeader, Title: "team"}
	boundOK(t, s.CreateTask(ctx, parent))
	child := &core.Task{ID: "worker", ProjectID: p.ID, ParentID: parent.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "work"}
	boundOK(t, s.CreateTask(ctx, child))
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	reached := false
	e.opts.PrepareRun = func(_ context.Context, _ *core.Task, _ *core.Project, model *core.Employee, _ string) (RunSetup, error) {
		if model.IsACPEmployee() {
			reached = true
			return RunSetup{}, errors.New("offline stop before native launch")
		}
		return RunSetup{}, nil
	}
	leader := acpRootContext(InteractiveWorkbenchRequest(ctx), parent, p)
	if !scopeOf(leader).leads(parent) {
		t.Skip("interactive ACP unsupported")
	}
	e.mu.Lock()
	j := e.newJobLocked(acpChildContext(leader, child, true), child)
	j.admitted = emp
	j.timings = &phaseClock{}
	e.mu.Unlock()
	e.run(j)
	switches, _, _ := fallbackEvents(t, s, child.ID)
	if !reached || len(switches) != 1 || switches[0].ToProvider != core.ACPProviderID || j.timings != nil {
		t.Fatalf("fallback=%+v reached=%v err=%v", switches, reached, j.err)
	}
	rows, err := s.ReadPhases(ctx, parent.ID)
	boundOK(t, err)
	if len(rows) != 1 || rows[0].Sample != nil {
		t.Fatal(rows)
	}
}

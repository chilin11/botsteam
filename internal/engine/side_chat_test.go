package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

func sideChatFixture(t *testing.T, provider http.HandlerFunc) (*Engine, SideChatRequest) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "side.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, db)
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = evalSymlinks(t, t.TempDir())
	p.Mode, p.DefaultEmployeeID = core.ModeDirect, "bot_frontend"
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConversation(ctx, p.ID, "side")
	if err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, func(permissions.Request) { t.Error("unexpected audit") })
	host := &SideChatHost{Broker: broker, BridgeURL: "http://127.0.0.1:9/api/runtime", ExtensionPath: "unused"}
	opts := Options{SideChat: host, Worktrees: worktree.NewManager(evalSymlinks(t, t.TempDir())), MaxConcurrentRuns: 4, PiPath: "/nonexistent/pi", AgentDir: t.TempDir(), SessionDir: t.TempDir()}
	if provider != nil {
		opts.PiPath = os.Getenv("BOTSTEAM_PI_PATH")
		if opts.PiPath == "" {
			opts.PiPath, _ = filepath.Abs("../../resources/pi-engine/pi")
		}
		if _, err = os.Stat(opts.PiPath); err != nil {
			db.Close()
			t.Skip("bundled Pi unavailable")
		}
		host.ExtensionPath, _ = filepath.Abs("../../resources/extensions/control-entry.ts")
		bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			run, err := broker.Lookup(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			var receipt piruntime.SideChatReceipt
			if err != nil || !run.IsSideChat() || run.TaskID != "" || r.URL.Path != "/api/runtime/side-chat-ready" || json.NewDecoder(r.Body).Decode(&receipt) != nil || !piruntime.ConfirmSideChatReady(run.Context, run.RunID, receipt) {
				http.Error(w, "denied", 403)
				return
			}
			fmt.Fprint(w, `{"ready":true}`)
		}))
		t.Cleanup(bridge.Close)
		host.BridgeURL = bridge.URL + "/api/runtime"
		model := httptest.NewServer(provider)
		t.Cleanup(model.Close)
		models := fmt.Sprintf(`{"providers":{"offline":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"offline-model","contextWindow":32768,"maxTokens":1024}]}}}`, model.URL+"/v1")
		if err = os.WriteFile(filepath.Join(opts.AgentDir, "models.json"), []byte(models), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := NewEngine(db, opts)
	t.Cleanup(func() {
		if err := e.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return e, SideChatRequest{SideChatTarget: SideChatTarget{Owner: "local", ProjectID: p.ID, ConversationID: c.ID, Channel: core.ChannelProject, AssignedEmployeeID: "bot_frontend", RequestID: core.NewID("side")}, Mode: core.ModeDirect, Question: "what is happening?"}
}
func sideEmit(string, any) error { return nil }

func TestSideChatIsolationAndPrivacy(t *testing.T) {
	ctx := t.Context()
	wire := make(chan string, 2)
	e, q := sideChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content any }
			Tools    []any
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Tools) != 0 {
			t.Error("provider request not isolated")
			http.Error(w, "bad", 400)
			return
		}
		wire <- fmt.Sprint(req.Messages)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"id":"fixture","model":"offline-model","choices":[{"index":0,"delta":{"role":"assistant","content":"side-answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30}}`)
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	})
	s := e.store
	main := &core.Task{ID: "main", ProjectID: q.ProjectID, ConversationID: q.ConversationID, AssignedEmployeeID: q.AssignedEmployeeID, Mode: q.Mode, Title: "main-secret"}
	if err := s.CreateTask(ctx, main); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, main.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "main-run", TaskID: main.ID, EmployeeID: main.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, main.ID, "main-run", "text_delta", "live-progress"); err != nil {
		t.Fatal(err)
	}
	before, err := s.LatestEventIDForProject(ctx, q.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(e.opts.SessionDir, "marker")
	if err = os.WriteFile(sentinel, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	q.Previous = []core.SideChatPair{{Question: "earlier", Answer: "earlier-answer"}}
	for _, off := range []bool{false, true} {
		q.RequestID = core.NewID("side")
		if off {
			if _, err = s.SetProjectMemoryPolicy(ctx, q.ProjectID, store.MemoryOff, 0); err != nil {
				t.Fatal(err)
			}
		}
		var meta SideChatMeta
		result, err := e.SideChat(ctx, q, func(kind string, data any) error {
			if kind == "meta" {
				meta = data.(SideChatMeta)
			}
			return nil
		})
		if err != nil || result.State != "done" || result.Answer != "side-answer" || result.Usage.Tokens == nil || result.Usage.Tokens.Output != 10 || !meta.Running || meta.HistoryDisabled != off {
			t.Fatal(result, meta, err)
		}
		prompt := <-wire
		if !strings.Contains(prompt, q.Question) || strings.Contains(prompt, "main-secret") == off || strings.Contains(prompt, "unconfirmed_progress") == off || strings.Contains(prompt, "earlier-answer") == off {
			t.Fatal(prompt)
		}
		status, err := e.SideChatStatus(ctx, q.SideChatTarget)
		if err != nil || status.Busy || status.Request == nil || status.Request.State != "done" {
			t.Fatal(status, err)
		}
		if _, err = e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatDuplicate) {
			t.Fatal(err)
		}
	}
	after, err := s.LatestEventIDForProject(ctx, q.ProjectID)
	if err != nil || before != after {
		t.Fatal(before, after, err)
	}
	tasks, err := s.ListConversationTasks(ctx, q.ProjectID, q.ConversationID)
	if err != nil || len(tasks) != 1 || tasks[0].Status != core.TaskRunning {
		t.Fatal(tasks, err)
	}
	run, err := s.GetLatestRunByTask(ctx, main.ID)
	if err != nil || run.ID != "main-run" || run.Status != core.RunRunning {
		t.Fatal(run, err)
	}
	entries, err := os.ReadDir(e.opts.SessionDir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	raw, err := os.ReadFile(sentinel)
	if err != nil || string(raw) != "unchanged" {
		t.Fatal(err)
	}
	if e.SchedulerStats().Active != 0 {
		t.Fatal(e.SchedulerStats())
	}
}

func TestSideChatCancelAndClose(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprint(shutdown), func(t *testing.T) {
			reached := make(chan struct{}, 1)
			e, q := sideChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return
				}
				reached <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(6 * time.Second):
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			done := make(chan SideChatResult, 1)
			go func() { out, _ := e.SideChat(ctx, q, sideEmit); done <- out }()
			select {
			case <-reached:
			case out := <-done:
				t.Fatal(out)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			status, err := e.SideChatStatus(ctx, q.SideChatTarget)
			if err != nil || !status.Busy || status.Request == nil || status.Request.State != "running" {
				t.Fatal(status, err)
			}
			other := q
			other.Owner = "other"
			if !errors.Is(e.CancelSideChat(other.SideChatTarget), ErrSideChatScope) {
				t.Fatal("foreign cancel")
			}
			other.RequestID = core.NewID("side")
			other.AssignedEmployeeID = "bot_leader"
			other.Mode = core.ModeLeader
			if _, err = e.SideChat(ctx, other, sideEmit); !errors.Is(err, ErrSideChatBusy) {
				t.Fatal(err)
			}
			if runs, jobs, cleanup := e.RuntimeActivity(); runs+jobs+cleanup != 0 {
				t.Fatal(runs, jobs, cleanup)
			}
			if shutdown {
				err = e.Close(ctx)
			} else {
				err = e.CancelSideChat(q.SideChatTarget)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case out := <-done:
				if out.State != "stopped" || out.Answer != "" {
					t.Fatal(out)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if e.SchedulerStats().Active != 0 {
				t.Fatal(e.SchedulerStats())
			}
		})
	}
}

func TestSideChatCoordinatorForkMode(t *testing.T) {
	e, q := sideChatFixture(t, nil)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := e.store.GetProject(ctx, q.ProjectID)
	must(err)
	p.Mode, p.LeaderEmployeeID = core.ModeLeader, "bot_leader"
	must(e.store.UpsertProject(ctx, p))
	q.AssignedEmployeeID = p.LeaderEmployeeID
	status, err := e.SideChatStatus(ctx, q.SideChatTarget)
	must(err)
	if !status.Available || status.Mode != core.ModeLeader {
		t.Fatal(status)
	}
	src := &core.Task{ID: "source", ProjectID: p.ID, AssignedEmployeeID: p.LeaderEmployeeID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "direct"}
	must(e.store.CreateTask(ctx, src))
	run := &core.Run{ID: "run_source", TaskID: src.ID, EmployeeID: src.AssignedEmployeeID, Status: core.RunRunning}
	must(e.store.CreateRun(ctx, run))
	anchor := store.ForkAnchor{Directory: "c-source", SessionID: "bt-source", Digest: strings.Repeat("a", 64)}
	ev, err := e.store.RecordForkAssistantEnd(ctx, src.ID, run.ID, `{"index":1}`, anchor)
	must(err)
	must(e.store.FinalizeTaskWithReply(ctx, src.ID, run.ID, core.TaskCompleted, core.RunSettled, "summary", "", nil, "reply"))
	fork, err := e.store.CommitFork(ctx, store.ForkCommit{SourceTaskID: src.ID, EventID: ev.ID, RequestID: "key", ConversationID: "conv_side_fork", SourceAnchor: anchor, EntryID: "abc12345", Body: "reply", SeedDirectory: "c-fork", SeedSessionID: "bt-fork", SeedSHA256: strings.Repeat("b", 64)})
	must(err)
	q.ConversationID = fork.ConversationID
	status, err = e.SideChatStatus(ctx, q.SideChatTarget)
	must(err)
	if !status.Available || status.Mode != core.ModeDirect {
		t.Fatal(status)
	}
	q.Mode = core.ModeLeader
	if _, err := e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatScope) {
		t.Fatal(err)
	}
	q.AssignedEmployeeID = "bot_frontend"
	status, err = e.SideChatStatus(ctx, q.SideChatTarget)
	must(err)
	if status.Available || status.Code != ErrSideChatScope.Error() || status.Mode != "" {
		t.Fatal(status)
	}
}

func TestSideChatAdmission(t *testing.T) {
	e, q := sideChatFixture(t, nil)
	ctx := t.Context()
	invalid := q
	invalid.ConversationID = ""
	if invalid.valid() {
		t.Fatal("empty conversation")
	}
	invalid = q
	invalid.Previous = make([]core.SideChatPair, 5)
	if invalid.valid() {
		t.Fatal("extra pairs")
	}
	invalid = q
	invalid.Question = strings.Repeat("中", 3000)
	if invalid.valid() {
		t.Fatal("byte limit")
	}
	if err := e.CancelSideChat(q.SideChatTarget); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatDuplicate) {
		t.Fatal(err)
	}
	q.RequestID = core.NewID("side")
	slots := e.scheduler()
	for i := 0; i < 3; i++ {
		if !slots.tryAcquire(q.ProjectID, slotWorker) {
			t.Fatal(i)
		}
	}
	if _, err := e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatCapacity) || slots.stats().Queued != 0 {
		t.Fatal(err, slots.stats())
	}
	for i := 0; i < 3; i++ {
		slots.release(q.ProjectID, slotWorker)
	}
	if _, err := e.store.UpdateConversationModel(ctx, q.ConversationID, q.ProjectID, q.AssignedEmployeeID, 0, &core.ModelSelection{ProviderID: "override", ModelID: "chosen", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	view, emp, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || emp.ModelID != "chosen" || view.Files {
		t.Fatal(view, err)
	}
	q.WorkspaceExpectation = &store.ExecutionExpectation{Mode: "managed_worktree", BindingID: "stale"}
	if _, err = e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatScope) {
		t.Fatal(err)
	}
	emp.ProviderID = core.ACPProviderID
	if err = e.store.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	status, err := e.SideChatStatus(ctx, q.SideChatTarget)
	if err != nil || status.Available || status.Code != "acp_unsupported" {
		t.Fatal(status, err)
	}
}

func TestSideChatDirectorylessAndSSH(t *testing.T) {
	e, q := sideChatFixture(t, nil)
	ctx := t.Context()
	p, err := e.store.ResolveDirectorylessProject(ctx, q.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	q.ProjectID, q.Channel, q.ConversationID = p.ID, core.ChannelDirect, ""
	view, _, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || view.Files || view.Root != "" {
		t.Fatal(view, err)
	}
	remote := &core.Project{ID: "proj_side_ssh", Name: "ssh", DefaultEmployeeID: q.AssignedEmployeeID, Mode: core.ModeDirect, SettingsJSON: "{}", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "authority", CanonicalRoot: "/srv/project", RootIdentity: "root", OS: "linux", Arch: "amd64"}}
	if err = e.store.UpsertProject(ctx, remote); err != nil {
		t.Fatal(err)
	}
	q.ProjectID = remote.ID
	if _, _, err = e.sideChatView(ctx, q.SideChatTarget); !errors.Is(err, ErrSideChatSSH) {
		t.Fatal(err)
	}
	epoch := uint64(1)
	e.opts.SideChat.Connection = func(id string) (string, remotessh.ConnectionStatus, error) {
		return "connected", remotessh.ConnectionStatus{ID: "connected", Stage: "ready", Epoch: epoch}, nil
	}
	first, _, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || !permissions.IsRemoteRootKey(first.Root) {
		t.Fatal(first, err)
	}
	epoch++
	second, _, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || second == first {
		t.Fatal(second, err)
	}
}

func TestHandoffPiConfirmedWindowReplacesOnlyGeneratedPacket(t *testing.T) {
	e, p, emp, _, next := handoverFixture(t)
	next.Description = "keep this" + handoffPrefix(0) + `[{"user":"text"}]`
	ctx := t.Context()
	plan, err := e.prepareAttemptPrompt(ctx, "", next, p, emp, t.TempDir(), sessionPlan{reason: portablePiReason, kind: sessionFresh}, false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a := attemptRun{e: e, j: &job{ctx: ctx}, t: next, emp: emp, attemptPromptPlan: plan, effective: &piruntime.EffectiveSettings{ContextWindow: 8192}}
	a.prompt.full += "\nextra steer"
	if err = a.refitPiHandoff(); err != nil || strings.Contains(a.prompt.full, "confirmed choice") || !strings.Contains(a.prompt.full, next.Description) || !strings.HasSuffix(a.prompt.full, "extra steer") {
		t.Fatal(a.prompt.full, err)
	}
	a.effective.ContextWindow = 128000
	for i := 0; i < 2; i++ {
		if err = a.refitPiHandoff(); err != nil || strings.Count(a.prompt.full, "confirmed choice") != 1 || !strings.HasSuffix(a.prompt.full, "extra steer") {
			t.Fatal(a.prompt.full, err)
		}
	}
}

func TestSideChatRevisionFenceBeforePrompt(t *testing.T) {
	e, q := sideChatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("provider reached after revocation")
		http.Error(w, "unexpected", 400)
	})
	ctx := t.Context()
	var changeErr error
	out, err := e.SideChat(ctx, q, func(kind string, _ any) error {
		if kind == "meta" {
			_, changeErr = e.store.SetProjectMemoryPolicy(ctx, q.ProjectID, store.MemoryOff, 0)
		}
		return changeErr
	})
	if changeErr != nil || !errors.Is(err, ErrSideChatScope) || out.State != "error" || out.Answer != "" {
		t.Fatal(out, err, changeErr)
	}
}

func TestSideChatLoopAndOwner(t *testing.T) {
	e, q := sideChatFixture(t, nil)
	ctx := t.Context()
	p, err := e.store.GetProject(ctx, q.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	job := &core.LoopJob{ProjectID: p.ID, Goal: "fixture", EmployeeID: q.AssignedEmployeeID, RunMode: core.ModeDirect, Mode: "count", MaxRuns: 2, Status: "active", NextRunAt: time.Now().Add(time.Hour), RootPath: p.RootPath}
	if err = e.store.CreateLoopJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	loop := q.SideChatTarget
	loop.ConversationID = job.ConversationID
	if status, err := e.SideChatStatus(ctx, loop); err != nil || status.Available || status.Code != "loop_unsupported" {
		t.Fatal(status, err)
	}
	task := &core.Task{ID: "owner", Title: "team", Mode: core.ModeLeader, AssignedEmployeeID: p.LeaderEmployeeID, ConversationID: q.ConversationID, ProjectID: p.ID}
	if err = e.store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if status, err := e.SideChatStatus(ctx, q.SideChatTarget); err != nil || status.Available || status.Code != "scope_changed" {
		t.Fatal(status, err)
	}
	q.AssignedEmployeeID = p.LeaderEmployeeID
	if v, _, err := e.sideChatView(ctx, q.SideChatTarget); err != nil || v.mode != core.ModeLeader {
		t.Fatal(v, err)
	}
}

func TestSideChatManagedViewWithoutLease(t *testing.T) {
	ctx := t.Context()
	e, q := sideChatFixture(t, nil)
	s := e.store
	p, err := s.GetProject(ctx, q.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-qm", "base"}} {
		if _, err := gitref.ManagedGit(ctx, p.RootPath, nil, 4096, args...); err != nil {
			t.Fatal(err)
		}
	}
	info, err := e.opts.Worktrees.Ensure(ctx, p.ID, p.RootPath, "side")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateExecutionBinding(ctx, core.ExecutionBinding{ID: "wb_side", ProjectID: p.ID, ConversationID: q.ConversationID, Generation: 1, Scope: "side", Kind: core.BindingManaged,
		RepositoryRoot: info.RepositoryRoot, RepositoryIdentity: info.RepositoryIdentity, CommonDir: info.CommonDir, CanonicalRoot: info.CanonicalRoot, BaseCommit: info.BaseCommit, BaseTree: info.BaseTree})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReadyExecutionBinding(ctx, b, info.WorktreeIdentity, info.HeadSHA); err != nil {
		t.Fatal(err)
	}
	if err = s.SelectExecution(ctx, p.ID, q.ConversationID, core.ExecutionRef{BindingID: b.ID, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	v, _, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || v.ViewRoot != info.CanonicalRoot || v.ViewRoot == p.RootPath || v.Root != p.RootPath {
		t.Fatal(v, err)
	}
	if _, err = e.SideChat(ctx, q, sideEmit); !errors.Is(err, ErrSideChatScope) {
		t.Fatal("missing worktree expectation", err)
	}
	current, err := s.ExecutionBinding(ctx, b.ID)
	if err != nil || current.LeaseEpoch != 0 || current.State != core.BindingReady {
		t.Fatal(current, err)
	}
	if err = e.ensureExecution(ctx, &v.managed); err != nil {
		t.Fatal(err)
	}
	defer e.releaseIdleExecution(ctx, b.ID)
	leased, _, err := e.sideChatView(ctx, q.SideChatTarget)
	if err != nil || leased.ViewRoot != v.ViewRoot || leased.managed.LeaseEpoch != v.managed.LeaseEpoch {
		t.Fatal(leased, err)
	}
}

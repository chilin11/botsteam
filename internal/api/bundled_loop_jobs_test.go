package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type scheduledModelRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools json.RawMessage `json:"tools"`
}

func (m scheduledModelRequest) text() (system, user, last string) {
	decode := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		json.Unmarshal(raw, &blocks)
		for _, b := range blocks {
			s += b.Text
		}
		return s
	}
	for _, msg := range m.Messages {
		if msg.Role == "system" || msg.Role == "developer" {
			system += decode(msg.Content)
		}
		if msg.Role == "user" {
			user = decode(msg.Content)
		}
	}
	if len(m.Messages) > 0 {
		last = m.Messages[len(m.Messages)-1].Role
	}
	return
}

type scheduledReply struct {
	Text, Tool string
	Args       any
	Tokens     int // reported usage, split evenly between input and output
}
type scheduledFixture struct {
	eng      *engine.Engine
	server   *api.Server
	db       *store.Store
	root     string
	ctx      context.Context
	requests atomic.Int32
	broker   *permissions.Broker
}

func newScheduledFixture(t *testing.T, reply func(scheduledModelRequest, int) scheduledReply) *scheduledFixture {
	t.Helper()
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	agent := filepath.Join(dir, "agent")
	os.MkdirAll(root, 0700)
	os.MkdirAll(agent, 0700)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	t.Cleanup(cancel)
	f := &scheduledFixture{root: root, ctx: ctx}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body scheduledModelRequest
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad fixture request", 400)
			return
		}
		n := int(f.requests.Add(1))
		if n > 100 {
			http.Error(w, "fixture budget exceeded", 400)
			return
		}
		result := reply(body, n)
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "scheduled-offline", "object": "chat.completion.chunk", "created": 1, "model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if result.Tool != "" {
			args, _ := json.Marshal(result.Args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("tool-%d", n), "type": "function", "function": map[string]any{"name": result.Tool, "arguments": string(args)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": result.Text}, nil)
			emit(map[string]any{}, "stop")
		}
		if result.Tokens > 0 {
			fmt.Fprintf(w, `data: {"id":"scheduled-offline","object":"chat.completion.chunk","created":1,"model":"fixture","choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`+"\n\n", result.Tokens/2, result.Tokens-result.Tokens/2, result.Tokens)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	models := map[string]any{"providers": map[string]any{"offline-scheduled": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "offline-only", "models": []any{map[string]any{"id": "fixture", "input": []string{"text"}, "contextWindow": 65536, "maxTokens": 4096}, map[string]any{"id": "fixture-alt", "input": []string{"text"}, "contextWindow": 65536, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	var err error
	f.db, err = store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := f.db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if err = f.db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"bot_leader", "bot_tester", "bot_backend_senior", "bot_reviewer", "bot_frontend"} {
		emp, _ := f.db.GetEmployee(ctx, id)
		emp.Name = id
		emp.ProviderID = "offline-scheduled"
		emp.ModelID = "fixture"
		emp.AutoCompact = false
		if err = f.db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	broker := permissions.New(time.Second, nil)
	f.broker = broker
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_read", "file_write", "shell"}}); err != nil {
		t.Fatal(err)
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	bridgeURL := ""
	f.eng = engine.NewEngine(f.db, engine.Options{PiPath: pi, AgentDir: agent, SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 3, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: root, ToolCapabilities: emp.ToolCapabilities, AutoApprove: f.eng.AutoApproveTask(ctx, task)})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	srv := api.NewServer(f.db, f.eng, nil, root)
	f.server = srv
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	bridgeURL = bridge.URL
	t.Cleanup(func() { f.eng.Close(context.Background()); bridge.Close() })
	return f
}
func (f *scheduledFixture) create(t *testing.T, mode string, count int) *core.LoopJob {
	t.Helper()
	job, err := f.eng.CreateLoopJob(f.ctx, engine.CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Fix local fixture", Criteria: "Fixture check passes", AssignedEmployeeID: "bot_frontend", Mode: mode, MaxRuns: count, IntervalSeconds: func() int {
		if mode == "interval" {
			return 60
		}
		return 0
	}()})
	if err != nil {
		t.Fatal(err)
	}
	return job
}
func (f *scheduledFixture) wait(t *testing.T, id string, predicate func(*core.LoopJob) bool) *core.LoopJob {
	t.Helper()
	for f.ctx.Err() == nil {
		job, err := f.db.GetLoopJob(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if predicate(job) {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := f.db.GetLoopJob(context.Background(), id)
	t.Fatalf("Loop did not settle: %+v context=%v", job, f.ctx.Err())
	return nil
}

func TestBundledScheduledLoopCountAndIsolation(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprint("complete=", complete), func(t *testing.T) {
			var history atomic.Bool
			f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
				raw, _ := json.Marshal(body)
				if n > 1 && strings.Contains(string(raw), "Iteration evidence 1") {
					history.Store(true)
				}
				status := "CONTINUE"
				if complete && n == 5 {
					status = "COMPLETE"
				}
				return scheduledReply{Text: fmt.Sprintf("Iteration evidence %d\nLOOP_STATUS: %s", n, status)}
			})
			normal, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "")
			if err != nil {
				t.Fatal(err)
			}
			job := f.create(t, "count", 5)
			if normal.ID == job.ConversationID {
				t.Fatal("Loop reused normal empty chat")
			}
			_, err = f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: job.ProjectID, ConversationID: job.ConversationID, Title: "unrelated", Description: "unrelated", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"})
			if err == nil {
				t.Fatal("ordinary message entered Loop session")
			}
			job = f.wait(t, job.ID, func(j *core.LoopJob) bool {
				return j.Status == "completed" || j.Status == "exhausted" || j.Status == "paused"
			})
			want := "exhausted"
			if complete {
				want = "completed"
			}
			if job.Status != want || job.Runs != 5 || f.requests.Load() != 5 {
				t.Fatalf("job=%+v requests=%d", job, f.requests.Load())
			}
			if !history.Load() {
				t.Fatal("iterations lost their own prior session history")
			}
			tasks, _ := f.db.ListTasksByProject(f.ctx, job.ProjectID)
			seen := map[int]bool{}
			for _, task := range tasks {
				if task.ConversationID == job.ConversationID {
					if task.Loop == nil || task.Loop.JobID != job.ID {
						t.Fatalf("lost loop ownership: %+v", task)
					}
					seen[task.Loop.Iteration] = true
				}
			}
			if len(seen) != 5 {
				t.Fatalf("iteration receipts=%v", seen)
			}
		})
	}
}

func TestBundledScheduledLoopSimpleRepeat(t *testing.T) {
	var repeatPrompt atomic.Bool
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		raw, _ := json.Marshal(body)
		if strings.Contains(string(raw), "COMPLETE does not end the repeating plan") {
			repeatPrompt.Store(true)
		}
		return scheduledReply{Text: fmt.Sprintf("Pass %d done.\nLOOP_STATUS: COMPLETE", n)}
	})
	job, err := f.eng.CreateLoopJob(f.ctx, engine.CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Read the local fixture once per iteration", AssignedEmployeeID: "bot_frontend", Mode: "count", MaxRuns: 3})
	if err != nil {
		t.Fatal(err)
	}
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Status != "active" })
	if job.Status != "exhausted" || job.Runs != 3 || f.requests.Load() != 3 || !repeatPrompt.Load() {
		t.Fatalf("COMPLETE ended an unconditioned plan early or lost repeat instructions: %+v requests=%d prompt=%v", job, f.requests.Load(), repeatPrompt.Load())
	}
}

func TestBundledScheduledLoopIntervalStopResume(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := newScheduledFixture(t, func(_ scheduledModelRequest, n int) scheduledReply {
		if n == 1 {
			once.Do(func() { close(started) })
			select {
			case <-release:
			case <-time.After(20 * time.Second):
			}
		}
		return scheduledReply{Text: "Check succeeded.\nLOOP_STATUS: COMPLETE"}
	})
	job := f.create(t, "interval", 0)
	if f.requests.Load() != 0 || job.CurrentTaskID != "" {
		t.Fatal("interval ran before first due time")
	}
	if err := f.eng.DispatchLoops(f.ctx, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	for i := 0; i < 3; i++ {
		if err := f.eng.DispatchLoops(f.ctx, job.NextRunAt.Add(10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	current, _ := f.db.GetLoopJob(f.ctx, job.ID)
	if current.Runs != 1 || f.requests.Load() != 1 {
		t.Fatal("overlapping or catch-up fire")
	}
	close(release)
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.CurrentTaskID == "" && j.Runs == 1 })
	if job.Status != "active" || job.LastOutcome != "COMPLETE" || !job.NextRunAt.After(time.Now()) {
		t.Fatalf("one successful check ended the schedule: %+v", job)
	}
	paused, err := f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.eng.DispatchLoops(f.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if f.requests.Load() != 1 {
		t.Fatal("stopped schedule fired")
	}
	if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, true); err == nil {
		t.Fatal("stale revision resumed plan")
	}
	job, err = f.eng.SetLoopJobActive(f.ctx, job.ID, paused.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.eng.DispatchLoops(f.ctx, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.CurrentTaskID == "" && j.Runs == 2 })
	if job.Status != "active" {
		t.Fatalf("resumed interval stopped: %+v", job)
	}
	if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false); err != nil {
		t.Fatal(err)
	}
}

func TestBundledScheduledWorkflowIssueFixCheckPublish(t *testing.T) {
	for _, mode := range []string{"count", "interval"} {
		t.Run(mode, func(t *testing.T) { runScheduledWorkflowChain(t, mode) })
	}
}

func runScheduledWorkflowChain(t *testing.T, mode string) {
	var fixed, checked, published atomic.Bool
	f := newScheduledFixture(t, func(body scheduledModelRequest, _ int) scheduledReply {
		system, user, last := body.text()
		switch {
		case strings.Contains(system, "Selected role: bot_tester"):
			return scheduledReply{Text: "Issue fixture: version.txt should be fixed."}
		case strings.Contains(system, "Selected role: bot_backend_senior"):
			if last != "tool" {
				return scheduledReply{Tool: "write", Args: map[string]any{"path": "version.txt", "content": "fixed\n"}}
			}
			fixed.Store(true)
			return scheduledReply{Text: "Fixed version.txt."}
		case strings.Contains(system, "Selected role: bot_reviewer"):
			if last != "tool" {
				return scheduledReply{Tool: "bash", Args: map[string]any{"command": "test \"$(cat version.txt)\" = fixed && printf checked > checked.txt"}}
			}
			checked.Store(true)
			return scheduledReply{Text: "Local check passed."}
		case strings.Contains(system, "Selected role: bot_frontend"):
			if last != "tool" {
				return scheduledReply{Tool: "bash", Args: map[string]any{"command": "test -f checked.txt && mkdir -p release && cp version.txt release/artifact.txt"}}
			}
			published.Store(true)
			return scheduledReply{Text: "Published only to local release/artifact.txt."}
		default:
			if strings.Contains(user, "Delegation update") {
				return scheduledReply{Text: "All four workflow steps delivered.\nLOOP_STATUS: COMPLETE"}
			}
			return scheduledReply{Tool: "workflow_run", Args: map[string]any{"workflow": "Issue Fix Check Publish", "goal": "Run local fixture"}}
		}
	})
	flow := &core.Workflow{Name: "Issue Fix Check Publish", Description: "Local offline issue-to-release fixture", Steps: []core.WorkflowStep{{Key: "issue", EmployeeID: "bot_tester", Title: "Inspect issue"}, {Key: "fix", EmployeeID: "bot_backend_senior", Title: "Fix issue", DependsOn: []string{"issue"}}, {Key: "check", EmployeeID: "bot_reviewer", Title: "Check fix", DependsOn: []string{"fix"}}, {Key: "publish", EmployeeID: "bot_frontend", Title: "Publish locally", DependsOn: []string{"check"}}}}
	if err := f.db.SaveWorkflow(f.ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	maxRuns, interval := 6, 0
	if mode == "interval" {
		maxRuns, interval = 0, 60
	}
	job, err := f.eng.CreateLoopJob(f.ctx, engine.CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Produce locally checked release artifact", Criteria: "Local release artifact is fixed", Mode: mode, MaxRuns: maxRuns, IntervalSeconds: interval, WorkflowID: flow.ID})
	if err != nil {
		t.Fatal(err)
	}
	if mode == "interval" {
		if err = f.eng.DispatchLoops(f.ctx, job.NextRunAt); err != nil {
			t.Fatal(err)
		}
	}
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.CurrentTaskID == "" && j.Runs == 1 })
	wantStatus := "completed"
	if mode == "interval" {
		wantStatus = "active"
	}
	if job.Status != wantStatus || job.Runs != 1 {
		t.Fatalf("workflow Loop=%+v", job)
	}
	if mode == "interval" {
		if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false); err != nil {
			t.Fatal(err)
		}
	}
	artifact, err := os.ReadFile(filepath.Join(f.root, "release/artifact.txt"))
	if err != nil || string(artifact) != "fixed\n" || !fixed.Load() || !checked.Load() || !published.Load() {
		t.Fatalf("chain did not really execute: artifact=%q err=%v fix=%v check=%v publish=%v", artifact, err, fixed.Load(), checked.Load(), published.Load())
	}
	children, err := f.db.ListSubtasks(f.ctx, job.LastTaskID)
	if err != nil || len(children) != 4 {
		t.Fatalf("children=%d err=%v", len(children), err)
	}
	for _, child := range children {
		if child.Status != core.TaskCompleted || child.ConversationID != job.ConversationID {
			t.Fatalf("unsettled/mixed workflow child: %+v", child)
		}
	}
}

func TestBundledScheduledLoopStopsInFlightAndPausesOnBadOutcome(t *testing.T) {
	t.Run("stop while executing", func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		f := newScheduledFixture(t, func(_ scheduledModelRequest, n int) scheduledReply {
			if n == 1 {
				once.Do(func() { close(started) })
				select {
				case <-release:
				case <-time.After(20 * time.Second):
				}
			}
			return scheduledReply{Text: "Ready.\nLOOP_STATUS: COMPLETE"}
		})
		job := f.create(t, "count", 10)
		select {
		case <-started:
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
		job, _ = f.db.GetLoopJob(f.ctx, job.ID)
		if _, err := f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false); err != nil {
			close(release)
			t.Fatal(err)
		}
		close(release)
		job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.CurrentTaskID == "" && j.Status == "paused" })
		if err := f.eng.DispatchLoops(f.ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if job.Runs != 1 || f.requests.Load() != 1 {
			t.Fatal("stop left future repetitions armed")
		}
		job, err := f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, true)
		if err != nil {
			t.Fatal(err)
		}
		job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Status == "completed" })
		if job.Runs != 2 || f.requests.Load() != 2 {
			t.Fatalf("resume replayed or lost an iteration: %+v", job)
		}
	})
	for _, reply := range []string{"Need external access.\nLOOP_STATUS: BLOCKED", "No valid marker"} {
		t.Run(reply, func(t *testing.T) {
			f := newScheduledFixture(t, func(_ scheduledModelRequest, _ int) scheduledReply { return scheduledReply{Text: reply} })
			job := f.create(t, "count", 20)
			job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Status == "paused" })
			if job.Runs != 1 || f.requests.Load() != 1 {
				t.Fatalf("blocked/bad outcome was retried: %+v", job)
			}
			if err := f.eng.DispatchLoops(f.ctx, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if f.requests.Load() != 1 {
				t.Fatal("paused plan fired")
			}
		})
	}
}

func TestBundledScheduledWorkflowStopCancelsQueuedSteps(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := newScheduledFixture(t, func(body scheduledModelRequest, _ int) scheduledReply {
		system, _, _ := body.text()
		if strings.Contains(system, "Selected role: bot_frontend") {
			once.Do(func() { close(started) })
			select {
			case <-release:
			case <-time.After(20 * time.Second):
			}
			return scheduledReply{Text: "First step settled."}
		}
		if strings.Contains(system, "Selected role: bot_reviewer") {
			return scheduledReply{Text: "The queued step must never execute."}
		}
		return scheduledReply{Tool: "workflow_run", Args: map[string]any{"workflow": "Stop Fixture", "goal": "fixture"}}
	})
	flow := &core.Workflow{Name: "Stop Fixture", Description: "Exercise stop propagation", Steps: []core.WorkflowStep{{Key: "first", EmployeeID: "bot_frontend", Title: "First"}, {Key: "second", EmployeeID: "bot_reviewer", Title: "Queued", DependsOn: []string{"first"}}}}
	if err := f.db.SaveWorkflow(f.ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	job, err := f.eng.CreateLoopJob(f.ctx, engine.CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Stop fixture", Criteria: "fixture", Mode: "count", MaxRuns: 10, WorkflowID: flow.ID})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	job, _ = f.db.GetLoopJob(f.ctx, job.ID)
	if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Status == "paused" && j.CurrentTaskID == "" })
	children, err := f.db.ListSubtasks(f.ctx, job.LastTaskID)
	if err != nil || len(children) != 2 {
		t.Fatalf("children=%+v err=%v", children, err)
	}
	for _, child := range children {
		if child.Status != core.TaskCancelled {
			t.Fatalf("workflow stop left a step running: %+v", child)
		}
	}
	if job.Runs != 1 || f.requests.Load() != 2 {
		t.Fatalf("queued step/future round executed: job=%+v requests=%d", job, f.requests.Load())
	}
}

func TestBundledScheduledLoopRealOneMinuteTimer(t *testing.T) {
	var firedAt atomic.Int64
	f := newScheduledFixture(t, func(_ scheduledModelRequest, _ int) scheduledReply {
		firedAt.Store(time.Now().UnixNano())
		return scheduledReply{Text: "Timed check ran.\nLOOP_STATUS: COMPLETE"}
	})
	job := f.create(t, "interval", 0)
	due := job.NextRunAt
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Runs == 1 && j.CurrentTaskID == "" })
	if firedAt.Load() < due.UnixNano() || job.Status != "active" || !job.NextRunAt.After(due) || f.requests.Load() != 1 {
		t.Fatalf("real timer failed: fired=%v due=%v job=%+v requests=%d", time.Unix(0, firedAt.Load()), due, job, f.requests.Load())
	}
	if _, err := f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, false); err != nil {
		t.Fatal(err)
	}
}

// The limit counts what the real engine reports, lets the iteration that crosses
// it finish, then pauses with a notification instead of starting another.
func TestBundledScheduledLoopPausesAtUsageLimit(t *testing.T) {
	f := newScheduledFixture(t, func(_ scheduledModelRequest, n int) scheduledReply {
		return scheduledReply{Text: fmt.Sprintf("Pass %d\nLOOP_STATUS: CONTINUE", n), Tokens: 1000}
	})
	job, err := f.eng.CreateLoopJob(f.ctx, engine.CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "tick", AssignedEmployeeID: "bot_frontend", Mode: "count", MaxRuns: 5, MaxTokens: 1500})
	if err != nil {
		t.Fatal(err)
	}
	settled := func(j *core.LoopJob) bool { return j.Status != "active" && j.CurrentTaskID == "" }
	job = f.wait(t, job.ID, settled)
	if job.Status != "paused" || job.Runs != 2 || job.TokensUsed != 2000 || !strings.HasPrefix(job.LastError, "Usage limit reached.") {
		t.Fatalf("limit: %+v", job)
	}
	if _, waiting, err := f.db.NotificationTargets(f.ctx, nil); err != nil || len(waiting) != 1 || waiting[0].LoopID != job.ID {
		t.Fatalf("no notification for the reached limit: %+v %v", waiting, err)
	}
	if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, true); err != nil {
		t.Fatal(err)
	}
	job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return settled(j) && j.Runs > 2 })
	if job.Status != "paused" || job.Runs != 4 || job.TokensUsed != 2000 {
		t.Fatalf("resume did not allow the same amount again: %+v", job)
	}
	if _, err = f.eng.SetLoopJobActive(f.ctx, job.ID, job.Revision, true); err != nil {
		t.Fatal(err)
	}
	if job = f.wait(t, job.ID, settled); job.Status != "exhausted" || job.Runs != 5 || f.requests.Load() != 5 {
		t.Fatalf("remaining run: %+v requests=%d", job, f.requests.Load())
	}
}

package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
	"botsteam/internal/store"
	"context"
	"encoding/json"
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
)

func TestBundledPiDelegatesWritesAndPreviews(t *testing.T) { runBundledTeam(t, false, false, false) }
func TestBundledPiBatchPlanDependenciesAndConvergence(t *testing.T) {
	runBundledTeam(t, true, false, false)
}

func TestBundledPiReceivesWholeLongDependencyBeforeTools(t *testing.T) {
	runBundledTeam(t, true, false, true)
}

// The plan names only the frontend; the engine appends the reviewer, which receives
// the engine-observed changed file instead of re-exploring the workspace.
func TestBundledPiAutomaticReviewGateReceivesObservedFiles(t *testing.T) {
	runBundledTeam(t, true, true, false)
}

func runBundledTeam(t *testing.T, batch, gate, longReply bool) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	root = resolved
	if gate {
		for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.org", "commit", "-qm", "baseline", "--allow-empty"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
		}
	}
	os.MkdirAll(agent, 0700)
	const page = `<!doctype html><html><body><h1>Hello World</h1><svg viewBox="0 0 100 100"><circle cx="50" cy="50" r="20"/></svg></body></html>`
	const shortReply = "Created [hello.html](./hello.html). File read back; preview requested, not visually verified."
	workerReply := shortReply
	if longReply {
		workerReply += "\n" + strings.Repeat("<全文标记 😀 e\u0301> \"page-boundary\" \\\n", 500) + "[End of original reply]"
	}
	var requests, workerCalls, reviewerCalls, resultCalls atomic.Int32
	var sawRoster, sawTools, sawDependency, sawDelivery, sawObserved atomic.Bool
	var leaderReads atomic.Int32
	withDispatch := !gate && !longReply
	const reference = "page.txt:24"
	guide := func(value string) string {
		return strings.Repeat("intro\n", 23) + value + "\n" + strings.Repeat("tail\n", 20) + "OUTSIDE_WINDOW"
	}
	if withDispatch {
		if err := os.WriteFile(filepath.Join(root, "page.txt"), []byte(guide("BEFORE_ONLY")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var inspected, verified atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools json.RawMessage `json:"tools"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad fixture request", 400)
			return
		}
		if requests.Add(1) > 16 {
			http.Error(w, "fixture request budget exceeded", 500)
			return
		}
		var system, user strings.Builder
		hasTool := false
		for _, m := range body.Messages {
			var text string
			if json.Unmarshal(m.Content, &text) != nil {
				var blocks []struct {
					Text string `json:"text"`
				}
				json.Unmarshal(m.Content, &blocks)
				for _, b := range blocks {
					text += b.Text
				}
			}
			if m.Role == "system" || m.Role == "developer" {
				system.WriteString(text)
			}
			if m.Role == "user" {
				user.WriteString(text)
			}
			if m.Role == "tool" {
				hasTool = true
			}
		}
		tools := string(body.Tools)
		wantDesktop := runtime.GOOS == "darwin"
		if strings.Contains(tools, `"team_list"`) && strings.Contains(tools, `"delegate_tasks"`) && strings.Contains(tools, `"preview_file"`) && strings.Contains(tools, `"computer_screenshot"`) == wantDesktop && strings.Contains(tools, `"computer_action"`) == wantDesktop && strings.Contains(tools, `"todo_write"`) {
			sawTools.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "offline-team", "object": "chat.completion.chunk", "created": 1, "model": "team-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		call := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		final := func(text string) {
			emit(map[string]any{"role": "assistant", "content": text}, nil)
			emit(map[string]any{}, "stop")
		}
		if strings.Contains(system.String(), "Selected role: Frontend Fixture") {
			turn := workerCalls.Add(1)
			if withDispatch && turn == 1 {
				_, packet, ok := strings.Cut(user.String(), "not permission grants):\n")
				var update struct {
					Read json.RawMessage `json:"suggested_read_batch"`
				}
				if !ok || json.NewDecoder(strings.NewReader(packet)).Decode(&update) != nil || string(update.Read) != `{"files":[{"path":"page.txt","ranges":[[12,36]]}]}` || strings.Contains(user.String(), "BEFORE_ONLY") || strings.Contains(system.String(), "page.txt") || !strings.Contains(tools, `"name":"read_batch"`) {
					t.Errorf("member first request: expected bounded dispatch read, got %s", update.Read)
					final("No dispatch hint")
				} else {
					call("verify-location", "read_batch", update.Read)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			if withDispatch {
				turn--
				if turn == 1 {
					last := body.Messages[len(body.Messages)-1]
					var text string
					if last.Role != "tool" || json.Unmarshal(last.Content, &text) != nil || !strings.Contains(text, "AFTER_ONLY") || !strings.Contains(text, readbatch.Version([]byte(guide("AFTER_ONLY")))) || strings.Contains(text, "OUTSIDE_WINDOW") {
						t.Error("member failed to check current bytes and version")
					} else {
						verified.Store(true)
					}
				}
			}
			switch turn {
			case 1:
				call("write-page", "write", map[string]any{"path": "hello.html", "content": page})
			case 2:
				call("read-page", "read", map[string]any{"path": "hello.html", "limit": 1})
			case 3:
				call("preview-page", "preview_file", map[string]any{"path": "hello.html"})
			default:
				final(workerReply)
			}
		} else if strings.Contains(system.String(), "Selected role: Reviewer Fixture") {
			if gate {
				var catalog []struct{ Function struct{ Name string } }
				if json.Unmarshal(body.Tools, &catalog) != nil || len(catalog) == 0 {
					t.Error("missing gate catalog")
				}
				for _, tool := range catalog {
					if !permissions.ReviewTool(tool.Function.Name) {
						t.Errorf("review advertised %q", tool.Function.Name)
					}
				}
			}
			_, raw, found := strings.Cut(user.String(), "Upstream deliveries (member reports, not independent verification):\n")
			var packet struct {
				Deliveries []struct {
					ID       string `json:"task_id"`
					Mode     string `json:"reply_mode"`
					Reply    string `json:"reply"`
					Revision int    `json:"revision"`
				} `json:"dependency_deliveries"`
			}
			if !found || json.NewDecoder(strings.NewReader(raw)).Decode(&packet) != nil || len(packet.Deliveries) != 1 || packet.Deliveries[0].Mode != "inline" || packet.Deliveries[0].ID == "" || packet.Deliveries[0].Revision != 1 || packet.Deliveries[0].Reply != workerReply {
				t.Error("reviewer did not receive the exact full upstream reply with its source before using tools")
			} else {
				sawDependency.Store(true)
			}
			if strings.Contains(user.String(), "Automatic review gate") && strings.Contains(user.String(), `"changed_files":["hello.html"]`) {
				sawObserved.Store(true)
			}
			if reviewerCalls.Add(1) == 1 {
				if gate && (!strings.Contains(user.String(), `"review_packet"`) || !strings.Contains(user.String(), `"attribution":"dependency_observed"`) || !strings.Contains(user.String(), `"diff":"@@`) || strings.Contains(system.String(), `"review_packet"`)) {
					t.Errorf("review packet=%v attribution=%v diff=%v system changed=%v", strings.Contains(user.String(), `"review_packet"`), strings.Contains(user.String(), `"attribution":"dependency_observed"`), strings.Contains(user.String(), `"diff":"@@`), strings.Contains(system.String(), `"review_packet"`))
				}
				call("review-read", "read", map[string]any{"path": "hello.html"})
			} else {
				final("Reviewed actual hello.html file: Hello World exists. No visual test performed.")
			}
		} else if strings.Contains(user.String(), `"status":"completed"`) {
			if strings.Contains(user.String(), `"ready_child_deliveries"`) && strings.Contains(user.String(), "preview requested, not visually verified") && strings.Contains(user.String(), `"handoff_revision":1`) {
				sawDelivery.Store(true)
			}
			if !batch && leaderReads.Add(1) == 1 {
				_, raw, found := strings.Cut(user.String(), "Delegation update (JSON):\n")
				var packet struct {
					Hint json.RawMessage `json:"suggested_read_batch"`
				}
				if !found || json.NewDecoder(strings.NewReader(raw)).Decode(&packet) != nil || string(packet.Hint) != `{"files":[{"path":"hello.html","ranges":[[1,1]]}]}` || !strings.Contains(tools, `"name":"read_batch"`) || strings.Contains(system.String(), "suggested_read_batch") {
					t.Errorf("bad leader packet: resume=%t hint=%s batch=%t", found, packet.Hint, strings.Contains(tools, `"name":"read_batch"`))
					final("Missing navigation")
				} else {
					call("leader-check", "read_batch", packet.Hint)
				}
			} else {
				if !batch {
					last := body.Messages[len(body.Messages)-1]
					var text string
					var result readbatch.Response
					if last.Role != "tool" || json.Unmarshal(last.Content, &text) != nil || json.Unmarshal([]byte(text), &result) != nil || len(result.Items) != 1 || result.Items[0].Version != readbatch.Version([]byte(page)) || len(result.Items[0].Ranges) != 1 || result.Items[0].Ranges[0].Text != page {
						t.Error("leader did not receive the cited page and current version")
					}
				}
				resultCalls.Add(1)
				final("Team delivered [hello.html](./hello.html). Persisted child deliveries consolidated without polling. Preview requested, no visual verification claim.")
			}
		} else if withDispatch && !hasTool {
			call("inspect-location", "read", map[string]any{"path": "page.txt", "offset": 10, "limit": 30})
		} else if hasTool && (!withDispatch || inspected.Swap(true)) {
			final("Waiting for the delegated frontend task.")
		} else {
			if withDispatch {
				if !strings.Contains(string(body.Messages[len(body.Messages)-1].Content), "BEFORE_ONLY") {
					t.Error("leader never observed source")
				}
				if err := os.WriteFile(filepath.Join(root, "page.txt"), []byte(guide("AFTER_ONLY")), 0600); err != nil {
					t.Error(err)
				}
			}
			if strings.Contains(user.String(), `"team_directory"`) && strings.Contains(user.String(), `"id":"bot_frontend"`) {
				sawRoster.Store(true)
			}
			if gate {
				// Resolve IDs from the actual wire roster; fixture selection is deterministic, not a model benchmark.
				var roster []struct{ ID, Focus string }
				_, array, _ := strings.Cut(user.String(), `"team_directory":`)
				if err := json.NewDecoder(strings.NewReader(array)).Decode(&roster); err != nil {
					t.Errorf("missing wire roster: %v", err)
					return
				}
				owners := map[string]string{}
				for _, candidate := range roster {
					owners[candidate.Focus] = candidate.ID
				}
				call("delegate-plan", "delegate_tasks", map[string]any{"plan_id": "hello-gate", "summary": "Create a page", "review": true, "review_scope": "changes", "reviewer_id": owners["Check static page artifacts"], "tasks": []any{
					map[string]any{"key": "page", "assigned_employee_id": owners["Build static page artifacts"], "assessment": map[string]any{"work_class": "routine", "selection_reason": "Owns static page artifacts", "required_tools": []string{"files"}}, "title": "Hello World page", "description": "Create hello.html, read it back and request preview_file. Preserve unrelated files.", "acceptance": "Actual hello.html exists and is read back; preview requested."},
				}})
			} else if batch {
				call("delegate-plan", "delegate_tasks", map[string]any{"plan_id": "hello-v1", "shared_context": "See " + reference, "summary": "Create a page, then independently review its real file", "tasks": []any{
					map[string]any{"key": "review", "assigned_employee_id": "bot_reviewer", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit reviewer fixture requested by this test"}, "title": "Review page", "description": "Read hello.html after frontend delivery and report actual findings.", "acceptance": "Read the actual file; report findings, never claim a visual test.", "depends_on": []string{"page"}},
					map[string]any{"key": "page", "assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit frontend fixture for the specified local page"}, "title": "Hello World page", "description": "Create hello.html, read it back and request preview_file. Preserve unrelated files.", "acceptance": "Actual hello.html exists and is read back; preview requested."},
				}})
			} else {
				call("delegate-frontend", "delegate_task", map[string]any{"assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit frontend fixture for the specified local page"}, "title": "Hello World page", "description": "Create hello.html, read it back and request preview_file. Preserve unrelated files. See " + reference})
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline-team": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "team-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	p.Mode = core.ModeLeader
	db.UpsertProject(ctx, p)
	for _, id := range []string{"bot_leader", "bot_frontend", "bot_reviewer"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.ProviderID = "offline-team"
		emp.ModelID = "team-fixture"
		emp.ThinkingLevel = "off"
		emp.AutoCompact = false
		if id == "bot_frontend" {
			emp.Name = "Frontend Fixture"
		}
		if id == "bot_reviewer" {
			emp.Name = "Reviewer Fixture"
		}
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	if gate {
		for _, custom := range []core.Employee{
			{ID: "custom-pages", Name: "Frontend Fixture", Role: "studio", TaskLevel: "mid", DispatchFocus: "Build static page artifacts", ToolCapabilities: []string{"files", "browser"}},
			{ID: "custom-check", Name: "Reviewer Fixture", Role: "reviewer", TaskLevel: "junior", DispatchFocus: "Check static page artifacts", ToolCapabilities: []string{"files", "review"}},
		} {
			custom.ProviderID, custom.ModelID, custom.ThinkingLevel = "offline-team", "team-fixture", "off"
			if err := db.UpsertEmployee(ctx, &custom); err != nil {
				t.Fatal(err)
			}
		}
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	bridgeURL := ""
	var srv *api.Server
	var sessions string
	if !batch {
		sessions = filepath.Join(dir, "private/sessions")
	}
	eng := engine.NewEngine(db, engine.Options{SessionDir: sessions, ReviewProbe: func(ctx context.Context, t *core.Task, root string, visit func() error) error {
		return srv.ReviewProbe(ctx, t, root, visit)
	}, PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 1, PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root, ReadOnly: task.ReadOnly, ReviewOnly: task.Kind == core.TaskKindReview})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv = api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Call frontend to create Hello World"})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, task.ID)
		if latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ctx.Err() != nil || task.Status != core.TaskCompleted {
		t.Fatalf("team failed: status=%s result=%s context=%v", task.Status, task.ResultSummary, ctx.Err())
	}
	children, _ := db.ListSubtasks(ctx, task.ID)
	expected := 1
	if batch {
		expected = 2
	}
	if len(children) != expected {
		t.Fatalf("bad delegation count: %+v", children)
	}
	for _, child := range children {
		if child.Status != core.TaskCompleted {
			t.Fatalf("child failed: %+v", child)
		}
		// The settled member reply's opening sentence becomes its team-chat headline.
		stored, err := db.GetTask(ctx, child.ID)
		if err != nil || stored.Handoff == nil || stored.Handoff.Headline == "" || strings.ContainsAny(stored.Handoff.Headline, "[]()\n") {
			t.Fatalf("member headline missing or not plain: %+v %v", stored.Handoff, err)
		}
	}
	if task.Handoff != nil && task.Handoff.Headline != "" {
		t.Fatalf("leader root must not carry a member headline: %q", task.Handoff.Headline)
	}
	if gate {
		review := core.Task{}
		for _, child := range children {
			if child.Kind == core.TaskKindReview {
				review = child
			} else if child.AssignedEmployeeID != "custom-pages" {
				t.Fatalf("custom implementer was replaced by %q", child.AssignedEmployeeID)
			}
		}
		if review.Kind != core.TaskKindReview || review.AssignedEmployeeID != "custom-check" || !sawObserved.Load() {
			t.Fatalf("review gate missing or did not receive observed files: kind=%q member=%s observed=%t", review.Kind, review.AssignedEmployeeID, sawObserved.Load())
		}
	}
	if !sawDelivery.Load() || resultCalls.Load() != 1 || !batch && leaderReads.Load() != 2 || batch && (!sawDependency.Load() || reviewerCalls.Load() != 2) {
		t.Fatalf("missing dependency/delivery convergence: delivery=%t dependency=%t review=%d final=%d", sawDelivery.Load(), sawDependency.Load(), reviewerCalls.Load(), resultCalls.Load())
	}
	actual, err := os.ReadFile(filepath.Join(root, "hello.html"))
	if err != nil || string(actual) != page {
		t.Fatal("actual worker artifact missing", err)
	}
	events, err := db.ListEventsForProject(ctx, p.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	preview := false
	plans := 0
	for _, ev := range events {
		if ev.Type == "dependency_reply_page" {
			t.Fatal("automatic handoff should not require a paging call")
		}
		if ev.Type == "team_plan" {
			plans++
		}
		if ev.Type == "workspace_preview" {
			preview = true
		}
		if strings.HasPrefix(ev.Type, "tool_execution_") && !json.Valid([]byte(ev.Payload)) {
			t.Fatal("invalid persisted tool JSON")
		}
	}
	wantWorker := int32(4)
	if withDispatch {
		wantWorker++
		if !verified.Load() {
			t.Fatal("member never verified the dispatch location")
		}
		t.Log("member first request used the coordinator's 25-line window; current content and version verified")
	}
	if !preview || !sawRoster.Load() || !sawTools.Load() || workerCalls.Load() != wantWorker || len(broker.List(p.ID)) != 0 {
		t.Fatalf("incomplete chain: preview=%t roster=%t tools=%t workerCalls=%d approvals=%d", preview, sawRoster.Load(), sawTools.Load(), workerCalls.Load(), len(broker.List(p.ID)))
	}
	if batch && plans != 1 {
		t.Fatal("complete plan not persisted exactly once", plans)
	}
	t.Logf("actual bundled Pi: batch=%t children=%d frontend tool turns=%d reviewer turns=%d result retrievals=%d; %d localhost requests, zero paid inference", batch, len(children), workerCalls.Load(), reviewerCalls.Load(), resultCalls.Load()-1, requests.Load())
}

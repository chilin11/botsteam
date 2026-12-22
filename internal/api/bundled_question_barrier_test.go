package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

type fixtureCall struct{ name, args string }

type questionRun struct {
	server   *api.Server
	eng      *engine.Engine
	db       *store.Store
	project  *core.Project
	task     *core.Task
	root     string
	requests *atomic.Int32
	tools    chan []string // tool-role messages seen by the second model request
}

// startQuestionRun drives the shipped Pi against a localhost fake upstream.
// First response: calls. Later responses: a final text. File writes are
// pre-granted so only the question barrier can prevent them.
func startQuestionRun(t *testing.T, calls []fixtureCall, wrap func(http.Handler) http.Handler) *questionRun {
	t.Helper()
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	dir := t.TempDir()
	root, agent := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent")
	for _, p := range []string{root, agent} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := &questionRun{root: root, requests: &atomic.Int32{}, tools: make(chan []string, 4)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil {
			http.Error(w, "bad fixture request", 400)
			return
		}
		n := r.requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "barrier", "object": "chat.completion.chunk", "created": 1, "model": "question-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if n == 1 {
			var list []any
			for i, c := range calls {
				list = append(list, map[string]any{"index": i, "id": fmt.Sprintf("call_%d_%s", i, c.name), "type": "function", "function": map[string]string{"name": c.name, "arguments": c.args}})
			}
			emit(map[string]any{"role": "assistant", "tool_calls": list}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			var tools []string
			for _, m := range body.Messages {
				if m.Role == "tool" {
					var text string
					_ = json.Unmarshal(m.Content, &text)
					tools = append(tools, text)
				}
			}
			select {
			case r.tools <- tools:
			default:
			}
			emit(map[string]any{"role": "assistant", "content": "Continued after the decision."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture-only", "models": []any{map[string]any{"id": "question-fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	for name, data := range map[string][]byte{"models.json": raw, "settings.json": []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`)} {
		if err := os.WriteFile(filepath.Join(agent, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.InitTaskNotifications(ctx); err != nil {
		t.Fatal(err)
	}
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.RootPath = root
	if err := db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	emp, _ := db.GetEmployee(ctx, "bot_leader")
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "question-fixture", "off", false
	if err := db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(10*time.Second, nil)
	broker.SetPolicy(permissions.Policy{ProjectID: project.ID, Root: root, Capabilities: []string{"file_write"}})
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	server := api.NewServer(db, eng, nil, root)
	server.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	var handler http.Handler = server
	if wrap != nil {
		handler = wrap(server)
	}
	bridge := httptest.NewServer(handler)
	t.Cleanup(func() { cancel(); _ = eng.Close(context.Background()); bridge.Close() })
	bridgeURL = bridge.URL
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "Question barrier"})
	if err != nil {
		t.Fatal(err)
	}
	r.server, r.eng, r.db, r.project, r.task = server, eng, db, project, task
	return r
}

func (r *questionRun) nextQuestion(t *testing.T, notID string) engine.UserQuestion {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, q := range r.eng.PendingQuestions(r.project.ID) {
			if q.ID != notID {
				return q
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("no pending question appeared")
	return engine.UserQuestion{}
}

func (r *questionRun) settle(t *testing.T) []string {
	t.Helper()
	var tools []string
	select {
	case tools = <-r.tools:
	case <-time.After(15 * time.Second):
		t.Fatal("Pi did not continue after the answer")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		task, _ := r.db.GetTask(context.Background(), r.task.ID)
		if task != nil && store.Terminal(task.Status) && r.eng.ActiveCount() == 0 {
			if task.Status != core.TaskCompleted {
				t.Fatal("task did not complete", task.Status, task.ResultSummary)
			}
			return tools
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("task did not settle")
	return nil
}

const askArgs = `{"question":"Create the scratch file?","options":[{"label":"Yes"},{"label":"No"}]}`
const writeArgs = `{"path":"barrier.txt","content":"written before answer"}`

func TestNotificationsAPIQuestionAcrossReceipts(t *testing.T) {
	r := startQuestionRun(t, []fixtureCall{{"ask_user", `{"question":"Private question /absolute/path","options":[{"label":"Private option A"},{"label":"Private option B"}]}`}}, nil)
	q := r.nextQuestion(t, "")
	call := func(method, path, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost:8099"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+r.server.LoginToken())
		w := httptest.NewRecorder()
		r.server.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	type questionAction struct {
		ID, Kind  string
		TaskID    string `json:"task_id"`
		RunID     string `json:"run_id"`
		ProjectID string `json:"project_id"`
		Read      bool
	}
	get := func() (string, []questionAction) {
		var inbox struct {
			ServerID string `json:"server_id"`
			Pending  []questionAction
		}
		raw := call("GET", "/api/notifications", "")
		if strings.Contains(raw, "Private ") || strings.Contains(raw, "/absolute/path") || json.Unmarshal([]byte(raw), &inbox) != nil {
			t.Fatalf("unsafe or invalid question projection: %s", raw)
		}
		return inbox.ServerID, inbox.Pending
	}
	id, actions := get()
	if len(actions) != 1 || actions[0].ID != "q:"+q.ID || actions[0].Kind != "question_pending" || actions[0].TaskID != q.TaskID || actions[0].RunID != q.RunID || actions[0].ProjectID != q.ProjectID || actions[0].Read {
		t.Fatalf("incorrect question projection: %+v", actions)
	}
	mark := fmt.Sprintf(`{"server_id":%q,"id":%q,"state":"read"}`, id, actions[0].ID)
	call("POST", "/api/notifications/receipt", mark)
	if _, actions = get(); len(actions) != 1 || !actions[0].Read {
		t.Fatalf("read hid the pending question: %+v", actions)
	}
	call("POST", "/api/questions/"+q.ID+"/answer", fmt.Sprintf(`{"task_id":%q,"run_id":%q,"choice_index":0}`, q.TaskID, q.RunID))
	call("POST", "/api/notifications/receipt", mark)
	if _, actions = get(); len(actions) != 0 {
		t.Fatalf("resolved question remained: %+v", actions)
	}
	r.settle(t)
}

// Side effects planned in the same response as a question must not run before
// or after the answer; the model has to decide again with the answer in hand.
func TestBundledPiQuestionBlocksSameResponseSideEffects(t *testing.T) {
	for name, calls := range map[string][]fixtureCall{
		"ask_then_write": {{"ask_user", askArgs}, {"write", writeArgs}},
		"write_then_ask": {{"write", writeArgs}, {"ask_user", askArgs}},
	} {
		t.Run(name, func(t *testing.T) {
			r := startQuestionRun(t, calls, nil)
			q := r.nextQuestion(t, "")
			time.Sleep(300 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(r.root, "barrier.txt")); !os.IsNotExist(err) {
				t.Fatal("write ran while the question was pending", err)
			}
			index := 0
			if _, err := r.eng.ResolveQuestion(context.Background(), q.ID, q.TaskID, q.RunID, engine.QuestionAnswer{ChoiceIndex: &index}); err != nil {
				t.Fatal(err)
			}
			tools := strings.Join(r.settle(t), "\n")
			if _, err := os.Stat(filepath.Join(r.root, "barrier.txt")); !os.IsNotExist(err) {
				t.Fatal("pre-planned write ran after the answer", err)
			}
			if !strings.Contains(tools, "NOT executed") || !strings.Contains(tools, `"label":"Yes"`) || r.requests.Load() != 2 {
				t.Fatal("model did not receive the answer and the blocked-action notice", r.requests.Load(), tools)
			}
		})
	}
}

// Two questions in one response run one after the other in the same Run.
func TestBundledPiParallelQuestionsAreSequential(t *testing.T) {
	r := startQuestionRun(t, []fixtureCall{{"ask_user", askArgs}, {"ask_user", `{"question":"Second decision?","options":[{"label":"Alpha"},{"label":"Beta"}]}`}}, nil)
	first := r.nextQuestion(t, "")
	if len(r.eng.PendingQuestions(r.project.ID)) != 1 {
		t.Fatal("second question was shown before the first was answered")
	}
	one := 1
	if _, err := r.eng.ResolveQuestion(context.Background(), first.ID, first.TaskID, first.RunID, engine.QuestionAnswer{ChoiceIndex: &one}); err != nil {
		t.Fatal(err)
	}
	second := r.nextQuestion(t, first.ID)
	if second.RunID != first.RunID || second.Question != "Second decision?" {
		t.Fatal("second question lost its Run or content", second)
	}
	if _, err := r.eng.ResolveQuestion(context.Background(), second.ID, second.TaskID, second.RunID, engine.QuestionAnswer{Text: "Gamma"}); err != nil {
		t.Fatal(err)
	}
	tools := strings.Join(r.settle(t), "\n")
	if !strings.Contains(tools, `"label":"No"`) || !strings.Contains(tools, `"text":"Gamma"`) || strings.Contains(tools, "wait for this Run") {
		t.Fatal("both answers did not reach the model", tools)
	}
}

// A transient bridge failure while waiting must not end the tool early or leave
// an answerable card without a consumer.
func TestBundledPiQuestionSurvivesTransientPollFailure(t *testing.T) {
	var failed atomic.Bool
	var mu sync.Mutex
	failures := 0
	wrap := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/api/runtime/tool" {
				raw, _ := io.ReadAll(req.Body)
				req.Body = io.NopCloser(strings.NewReader(string(raw)))
				var body struct {
					Name string `json:"name"`
					Args struct {
						RequestID string `json:"request_id"`
					} `json:"args"`
				}
				_ = json.Unmarshal(raw, &body)
				if body.Name == "ask_user" && body.Args.RequestID != "" && failed.CompareAndSwap(false, true) {
					mu.Lock()
					failures++
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":"simulated one-off poll failure"}`)
					return
				}
			}
			next.ServeHTTP(w, req)
		})
	}
	r := startQuestionRun(t, []fixtureCall{{"ask_user", askArgs}}, wrap)
	q := r.nextQuestion(t, "")
	deadline := time.Now().Add(5 * time.Second)
	for !failed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond)
	if !failed.Load() || r.requests.Load() != 1 || len(r.eng.PendingQuestions(r.project.ID)) != 1 {
		t.Fatal("transient failure ended the wait early", failed.Load(), r.requests.Load())
	}
	if _, err := r.eng.ResolveQuestion(context.Background(), q.ID, q.TaskID, q.RunID, engine.QuestionAnswer{Text: "KEEP_WAITING_ANSWER"}); err != nil {
		t.Fatal(err)
	}
	tools := strings.Join(r.settle(t), "\n")
	if !strings.Contains(tools, "KEEP_WAITING_ANSWER") || strings.Contains(tools, "simulated one-off poll failure") {
		t.Fatal("model did not receive the real answer", tools)
	}
	mu.Lock()
	defer mu.Unlock()
	if failures != 1 {
		t.Fatal("fixture failure count", failures)
	}
}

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

// The shipped Pi calls ask_user against the real Engine and HTTP bridge. Only a
// loopback fake upstream is used: no paid inference or actual cleanup commands.
func TestBundledPiQuestionWaitsAndContinuesSameRun(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	for _, kind := range []string{"choice", "custom", "cancel", "stop"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			dir := t.TempDir()
			root, agent := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent")
			for _, path := range []string{root, agent} {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var requests atomic.Int32
			resume, received := make(chan struct{}), make(chan string, 1)
			var once sync.Once
			release := func() { once.Do(func() { close(resume) }) }
			defer release()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, "bad fixture request", 400)
					return
				}
				n := requests.Add(1)
				if n == 2 {
					tool := ""
					for _, m := range body.Messages {
						if m.Role == "tool" {
							_ = json.Unmarshal(m.Content, &tool)
						}
					}
					received <- tool
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(delta any, reason any) {
					raw, _ := json.Marshal(map[string]any{"id": "question-fixture", "object": "chat.completion.chunk", "created": 1, "model": "question-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				tool := func(name string, args any) {
					raw, _ := json.Marshal(args)
					emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("question-call-%d", n), "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
					emit(map[string]any{}, "tool_calls")
				}
				switch {
				case n == 1:
					tool("ask_user", map[string]any{"question": "如何处理这个示例操作？", "options": []any{map[string]string{"label": "继续示例", "description": "工具权限仍需单独授权"}, map[string]string{"label": "暂不操作"}}})
				case n == 2 && kind == "choice":
					tool("write", map[string]string{"path": "must-need-permission.txt", "content": "This must not be written without approval."})
				default:
					emit(map[string]any{"role": "assistant", "content": "Continued the original task after the decision."}, nil)
					emit(map[string]any{}, "stop")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture-only", "models": []any{map[string]any{"id": "question-fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
			raw, _ := json.Marshal(models)
			for name, data := range map[string][]byte{"models.json": raw, "settings.json": []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`)} {
				if err := os.WriteFile(filepath.Join(agent, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			db, err := store.Open(filepath.Join(dir, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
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
			bridgeURL := ""
			runTokens := make(chan string, 1)
			eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
				token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: root})
				runTokens <- token
				return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
			}})
			server := api.NewServer(db, eng, nil, root)
			server.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
			bridge := httptest.NewServer(server)
			defer func() {
				release()
				cancel()
				_ = eng.Close(context.Background())
				bridge.Close()
			}()
			bridgeURL = bridge.URL
			do := func(method, path, token string, body any) (int, []byte) {
				t.Helper()
				var payload io.Reader
				if body != nil {
					raw, err := json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
					payload = strings.NewReader(string(raw))
				}
				req, err := http.NewRequestWithContext(ctx, method, bridge.URL+path, payload)
				if err != nil {
					t.Fatal(err)
				}
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				req.Header.Set("Content-Type", "application/json")
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				raw, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				return res.StatusCode, raw
			}
			login := server.LoginToken()
			task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "Ask then continue the same task"})
			if err != nil {
				t.Fatal(err)
			}
			var questions []engine.UserQuestion
			for ctx.Err() == nil {
				questions = eng.PendingQuestions(project.ID)
				if len(questions) == 1 {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			if len(questions) != 1 {
				latest, _ := db.GetTask(context.Background(), task.ID)
				t.Fatalf("no pending question: task=%+v timeout=%v", latest, ctx.Err())
			}
			q := questions[0]
			if q.TaskID != task.ID || q.EmployeeID != emp.ID || q.Status != "pending" {
				t.Fatal("question lost its Run owner", q)
			}
			var runtimeToken string
			select {
			case runtimeToken = <-runTokens:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if status, _ := do("GET", "/api/questions?project_id="+project.ID, "", nil); status != 401 {
				t.Fatal("anonymous question access", status)
			}
			status, snapshot := do("GET", "/api/questions?project_id="+project.ID, login, nil)
			if status != 200 || !strings.Contains(string(snapshot), q.ID) {
				t.Fatal("refresh could not recover the pending question", status, string(snapshot))
			}
			// The waiting Run's real Pi process group is visible to the resource
			// monitor; CPU appears from the second reading.
			for i := 0; i < 2; i++ {
				if i > 0 {
					time.Sleep(600 * time.Millisecond)
				}
				status, raw := do("GET", "/api/resources", login, nil)
				var res struct {
					Runs []engine.RunResource `json:"runs"`
				}
				if status != 200 || json.Unmarshal(raw, &res) != nil || len(res.Runs) != 1 {
					t.Fatal("resource sample", status, string(raw))
				}
				run := res.Runs[0]
				if run.TaskID != task.ID || run.EmployeeID != emp.ID || run.ProjectID != project.ID || run.RSSBytes <= 0 || run.Processes < 1 || (i == 1) != (run.CPUPercent != nil) {
					t.Fatalf("resource sample %d: %+v", i, run)
				}
			}
			if status, raw := do("GET", "/api/questions?project_id=another-project", login, nil); status != 200 || strings.TrimSpace(string(raw)) != "[]" {
				t.Fatal("question crossed project scope", status, string(raw))
			}
			answerPath := "/api/questions/" + q.ID + "/answer"
			if status, _ := do("POST", answerPath, runtimeToken, map[string]any{"task_id": task.ID, "run_id": q.RunID, "cancelled": true}); status != 401 {
				t.Fatal("model runtime identity answered a user question", status)
			}
			if status, _ := do("POST", answerPath, login, map[string]any{"task_id": task.ID, "run_id": "old-run", "cancelled": true}); status != 409 {
				t.Fatal("stale Run answer was accepted", status)
			}
			if status, _ := do("POST", answerPath, login, map[string]any{"task_id": task.ID, "run_id": q.RunID, "choice_index": 99}); status != 400 {
				t.Fatal("invalid option accepted", status)
			}
			if status, _ := do("POST", "/api/runtime/tool", runtimeToken, map[string]any{"name": "ask_user", "call_id": "wrong-call", "args": map[string]string{"request_id": q.ID}}); status != 409 {
				t.Fatal("another tool call polled this question", status)
			}
			time.Sleep(80 * time.Millisecond)
			active, _ := db.GetTask(ctx, task.ID)
			run, _ := db.GetLatestRunByTask(ctx, task.ID)
			if requests.Load() != 1 || active.Status != core.TaskRunning || run.ID != q.RunID || run.FinishedAt != nil {
				t.Fatal("question ended or advanced before an answer", requests.Load(), active, run)
			}
			if len(broker.List(project.ID)) != 0 {
				t.Fatal("asking a question requested tool permission")
			}
			answer := map[string]any{"task_id": task.ID, "run_id": q.RunID}
			switch kind {
			case "choice":
				answer["choice_index"] = 0
			case "custom":
				answer["text"] = "先列出候选，不执行"
			case "cancel":
				answer["cancelled"] = true
			case "stop":
				if status, _ := do("POST", "/api/tasks/"+task.ID+"/cancel", login, map[string]string{"run_id": q.RunID}); status != 200 {
					t.Fatal("stop failed", status)
				}
			}
			if kind != "stop" {
				if status, raw := do("POST", answerPath, login, answer); status != 200 {
					t.Fatal("answer rejected", status, string(raw))
				}
				var result string
				select {
				case result = <-received:
				case <-ctx.Done():
					t.Fatal("Pi never continued", ctx.Err())
				}
				for _, want := range []string{q.ID, "existing tool permissions still apply"} {
					if !strings.Contains(result, want) {
						t.Fatal("Pi did not receive the bound decision", result)
					}
				}
				var want string
				switch kind {
				case "choice":
					want = `"label":"继续示例"`
				case "custom":
					want = `"text":"先列出候选，不执行"`
				case "cancel":
					want = `"cancelled":true`
				}
				if !strings.Contains(result, want) {
					t.Fatal("answer changed in transit", result)
				}
				if status, _ := do("POST", answerPath, login, answer); status != 200 {
					t.Fatal("duplicate answer was not idempotent", status)
				}
				if status, _ := do("POST", answerPath, login, map[string]any{"task_id": task.ID, "run_id": q.RunID, "text": "conflicting answer"}); status != 400 {
					t.Fatal("conflicting second answer accepted", status)
				}
				release()
				if kind == "choice" {
					var pending []permissions.Request
					for ctx.Err() == nil {
						pending = broker.List(project.ID)
						if len(pending) > 0 {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
					if len(pending) != 1 || pending[0].Capability != "file_write" || pending[0].RunID != q.RunID {
						t.Fatal("decision bypassed file permission", pending)
					}
					if _, err := os.Stat(filepath.Join(root, "must-need-permission.txt")); !os.IsNotExist(err) {
						t.Fatal("file was written before permission", err)
					}
					if err := broker.ResolveScope(pending[0].ID, false, "once"); err != nil {
						t.Fatal(err)
					}
				}
			}
			for ctx.Err() == nil {
				active, err = db.GetTask(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				if store.Terminal(active.Status) && eng.ActiveCount() == 0 {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			wantStatus := core.TaskCompleted
			if kind == "stop" {
				wantStatus = core.TaskCancelled
			}
			if active.Status != wantStatus || ctx.Err() != nil {
				t.Fatal("question task did not settle", active.Status, active.ResultSummary, ctx.Err())
			}
			run, _ = db.GetLatestRunByTask(ctx, task.ID)
			if run.ID != q.RunID || run.FinishedAt == nil {
				t.Fatal("answer created another Run", run)
			}
			tasks, _ := db.ListTasksByProject(ctx, project.ID)
			if len(tasks) != 1 {
				t.Fatal("answer created another chat task", len(tasks))
			}
			events, _ := db.ListEvents(ctx, task.ID, 0, 500)
			starts, answered, cancelled := 0, 0, 0
			for _, event := range events {
				if event.Type == "run_starting" {
					starts++
				}
				if event.Type == "question_answered" {
					answered++
				}
				if event.Type == "question_cancelled" {
					cancelled++
				}
			}
			if starts != 1 || (kind == "stop" && (answered != 0 || cancelled != 1 || requests.Load() != 1)) || (kind != "stop" && (answered != 1 || cancelled != 0)) {
				t.Fatal("unexpected question lifecycle", starts, answered, cancelled, requests.Load())
			}
			if len(eng.PendingQuestions(project.ID)) != 0 {
				t.Fatal("terminal task retained a question")
			}
			if status, _ := do("POST", answerPath, login, map[string]any{"task_id": task.ID, "run_id": q.RunID, "cancelled": true}); status != 409 {
				t.Fatal("terminal card remained answerable", status)
			}
			if _, err := os.Stat(filepath.Join(root, "must-need-permission.txt")); !os.IsNotExist(err) {
				t.Fatal("question caused an unauthorized side effect", err)
			}
		})
	}
}

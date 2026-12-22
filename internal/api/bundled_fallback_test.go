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
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// Exercise the shipped Pi and real task/tool pipeline using only localhost.
// Quota failure must make ONE failed member request, then actual Leader writes;
// partial changes and a dependency that never ran are included in the takeover.
func TestBundledMemberQuotaFailureReturnsWorkToLeader(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	for _, tc := range []struct {
		name    string
		partial bool
		persist bool
	}{{"quota_before_work", false, true}, {"quota_after_partial_write", true, true}, {"fresh_leader_resume", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, agent := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent")
			for _, path := range []string{root, agent} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			var mu sync.Mutex
			workerCalls, leaderCalls := 0, 0
			takeoverPrompt := ""
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model    string `json:"model"`
					Messages []struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					} `json:"messages"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					http.Error(w, "bad fixture request", 400)
					return
				}
				lastUser := ""
				for _, message := range body.Messages {
					if message.Role != "user" {
						continue
					}
					var text string
					if json.Unmarshal(message.Content, &text) == nil {
						lastUser = text
					} else {
						var blocks []struct {
							Text string `json:"text"`
						}
						_ = json.Unmarshal(message.Content, &blocks)
						lastUser = ""
						for _, block := range blocks {
							lastUser += block.Text
						}
					}
				}
				mu.Lock()
				var callNo int
				switch body.Model {
				case "worker-fixture":
					workerCalls++
					callNo = workerCalls
				case "leader-fixture":
					leaderCalls++
					callNo = leaderCalls
					if callNo == 2 {
						takeoverPrompt = lastUser
					}
				}
				mu.Unlock()
				if body.Model == "worker-fixture" && (!tc.partial || callNo > 1) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"Worker fixture quota exhausted"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(delta any, finish any) {
					raw, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": body.Model, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				call := func(name string, args any) {
					raw, _ := json.Marshal(args)
					emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%s_%d", body.Model, callNo), "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
					emit(map[string]any{}, "tool_calls")
				}
				switch {
				case body.Model == "worker-fixture":
					call("write", map[string]any{"path": "page.html", "content": "PARTIAL_MEMBER_CHANGE"})
				case body.Model == "leader-fixture" && callNo == 1:
					call("delegate_tasks", map[string]any{"plan_id": "quota-plan", "summary": "Build page and its dependent output", "tasks": []any{
						map[string]any{"key": "page", "assigned_employee_id": "bot_frontend", "title": "Original page scope", "description": "Create page.html", "acceptance": "ORIGINAL_ACCEPTANCE_A", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Specified fixture file"}},
						map[string]any{"key": "dependent", "assigned_employee_id": "bot_frontend", "title": "Original dependent scope", "description": "Create dependent.txt after the page", "acceptance": "ORIGINAL_ACCEPTANCE_B", "depends_on": []string{"page"}, "assessment": map[string]any{"work_class": "routine", "selection_reason": "Specified output using the producer"}},
					}})
				case body.Model == "leader-fixture" && callNo == 2:
					call("write", map[string]any{"path": "page.html", "content": "LEADER_FINISHED_PAGE"})
				case body.Model == "leader-fixture" && callNo == 3:
					call("write", map[string]any{"path": "dependent.txt", "content": "LEADER_FINISHED_DEPENDENCY"})
				default:
					emit(map[string]any{"role": "assistant", "content": "Leader completed both remaining scopes directly."}, nil)
					emit(map[string]any{}, "stop")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture", "models": []any{
				map[string]any{"id": "leader-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096},
				map[string]any{"id": "worker-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096},
			}}}}
			raw, _ := json.Marshal(models)
			if err := os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(filepath.Join(dir, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			project, _ := db.GetProject(ctx, "proj_botsteam")
			project.RootPath, project.Mode = root, core.ModeLeader
			if err := db.UpsertProject(ctx, project); err != nil {
				t.Fatal(err)
			}
			for id, model := range map[string]string{"bot_leader": "leader-fixture", "bot_frontend": "worker-fixture"} {
				emp, _ := db.GetEmployee(ctx, id)
				emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", model, "off", false
				if err := db.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
			}
			broker := permissions.New(time.Second, nil)
			broker.SetPolicy(permissions.Policy{ProjectID: project.ID, Root: root, Capabilities: []string{"file_write"}})
			bridgeURL, sessions := "", ""
			if tc.persist {
				sessions = filepath.Join(dir, "sessions")
			}
			eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, SessionDir: sessions, MaxConcurrentRuns: 2, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
				token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: root})
				return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
			}})
			defer eng.Close(context.Background())
			server := api.NewServer(db, eng, nil, root)
			server.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
			bridge := httptest.NewServer(server)
			defer bridge.Close()
			bridgeURL = bridge.URL
			task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, Mode: core.ModeLeader, Title: "Finish both original scopes despite a failed member"})
			if err != nil {
				t.Fatal(err)
			}
			for ctx.Err() == nil {
				task, err = db.GetTask(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				if store.Terminal(task.Status) {
					usage, err := eng.GetTurnUsage(ctx, task.ID)
					if err == nil && usage.Ready {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			if task.Status != core.TaskCompleted || task.ResultSummary != "Leader completed both remaining scopes directly." {
				t.Fatalf("Leader did not finish takeover: %s %q (%v)", task.Status, task.ResultSummary, ctx.Err())
			}
			mu.Lock()
			wc, lc, prompt := workerCalls, leaderCalls, takeoverPrompt
			mu.Unlock()
			wantWorker := 1
			if tc.partial {
				wantWorker++
			}
			if wc != wantWorker || lc != 4 {
				t.Fatalf("unexpected retries/model switch: worker=%d leader=%d", wc, lc)
			}
			for _, field := range []string{`"leader_takeover_tasks":[`, "ORIGINAL_ACCEPTANCE_A", "ORIGINAL_ACCEPTANCE_B"} {
				if !strings.Contains(prompt, field) {
					t.Fatal("Leader did not receive the takeover contract", field)
				}
			}
			if tc.partial && !strings.Contains(prompt, `"changed_files":["page.html"]`) {
				t.Fatal("partial changes were lost from the takeover")
			}
			for name, expected := range map[string]string{"page.html": "LEADER_FINISHED_PAGE", "dependent.txt": "LEADER_FINISHED_DEPENDENCY"} {
				if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != expected {
					t.Fatal("Leader's actual tool write missing", name, string(data), err)
				}
			}
			children, _ := db.ListSubtasks(ctx, task.ID)
			if len(children) != 2 || children[0].Status != core.TaskFailed || children[1].Status != core.TaskFailed {
				t.Fatal("fallback recreated work or rewrote failed history", children)
			}
			for id, expected := range map[string]string{"bot_leader": "leader-fixture", "bot_frontend": "worker-fixture"} {
				emp, _ := db.GetEmployee(ctx, id)
				if emp.ModelID != expected || emp.ProviderID != "offline" {
					t.Fatal("fallback changed Bot configuration", emp)
				}
			}
		})
	}
}

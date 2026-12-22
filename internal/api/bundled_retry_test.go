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
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// Real bundled Pi and engine, with an isolated database and localhost provider.
func TestBundledRetryPersistsLiveSafeProgress(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := t.TempDir()
	root, agent := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent")
	for _, path := range []string{root, agent} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"type":"rate_limit_error","message":"fixture rate limit secret-token"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Recovered.\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}}
	raw, _ := json.Marshal(models)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
	if err = db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: filepath.Join(dir, "sessions"), PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "Answer briefly"})
	if err != nil {
		t.Fatal(err)
	}
	live := false
	for ctx.Err() == nil {
		events, err := db.ListEvents(ctx, task.ID, 0, 200)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := db.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type == "auto_retry_start" {
				var payload struct {
					Attempt  int    `json:"attempt"`
					Max      int    `json:"max_attempts"`
					Delay    int    `json:"delay_ms"`
					Category string `json:"category"`
					Status   int    `json:"status"`
				}
				if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil || payload.Attempt != 1 || payload.Max != 10 || payload.Delay != 2000 || payload.Category != "rate_limit" || payload.Status != 429 || strings.Contains(event.Payload, "secret-token") {
					t.Fatalf("unsafe or incorrect retry payload: %s", event.Payload)
				}
				if !store.Terminal(latest.Status) {
					live = true
				}
			}
		}
		if store.Terminal(latest.Status) {
			if latest.Status != core.TaskCompleted || latest.ResultSummary != "Recovered." || !live || calls.Load() != 2 {
				t.Fatalf("status=%s summary=%q live=%t calls=%d", latest.Status, latest.ResultSummary, live, calls.Load())
			}
			end := false
			for _, event := range events {
				if event.Type == "auto_retry_end" {
					end = true
					if strings.Contains(event.Payload, "secret-token") {
						t.Fatal("raw provider error leaked")
					}
				}
			}
			if !end {
				t.Fatal("missing retry end")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("retry fixture timed out")
}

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
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// Real bundled Pi, isolated database, and loopback-only provider; no paid API.
func TestBundledPiFailureDiagnosis(t *testing.T) {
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
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"type":"authentication_error","message":"Bearer secret-token https://private.invalid"}}`)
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
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
	if err := db.UpsertEmployee(ctx, emp); err != nil {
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
	for ctx.Err() == nil {
		latest, err := db.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !store.Terminal(latest.Status) {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if latest.Status != core.TaskFailed {
			t.Fatalf("status=%s summary=%s", latest.Status, latest.ResultSummary)
		}
		events, err := db.ListEvents(ctx, task.ID, 0, 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if strings.Contains(event.Payload, "secret-token") || strings.Contains(event.Payload, "private.invalid") {
				t.Fatal("raw provider error leaked to persisted event")
			}
			if event.Type != "task_failed" {
				continue
			}
			var output struct {
				Failure *core.PiFailure `json:"pi_failure"`
			}
			if err := json.Unmarshal([]byte(event.Payload), &output); err != nil {
				t.Fatal(err)
			}
			if output.Failure == nil || output.Failure.Source != "model" || output.Failure.Code != "authentication" {
				t.Fatalf("unexpected failure diagnosis: %s", event.Payload)
			}
			return
		}
		t.Fatal("missing task_failed event")
	}
	t.Fatal("bundled Pi failure fixture timed out")
}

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

// Real bundled Pi: a provider deleted mid-conversation fails one turn with a
// clear diagnosis, and once it is restored the SAME conversation continues with
// its earlier history instead of being wedged on the failed, history-less run.
func TestBundledDeletedProviderDoesNotWedgeConversation(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	os.MkdirAll(root, 0o700)
	os.MkdirAll(agent, 0o700)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		msgs := string(body.Messages)
		reply := "Noted the word."
		if strings.Contains(msgs, "Which word did I give you") {
			reply = "forgot"
			if strings.Contains(msgs, "Remember the word ALPHA") {
				reply = "The word was ALPHA."
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []map[string]any{
			{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": reply}, "finish_reason": nil}}},
			{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12}},
		} {
			raw, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	writeModels := func(present bool) {
		providers := map[string]any{}
		if present {
			providers["offline"] = map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}
		}
		raw, _ := json.Marshal(map[string]any{"providers": providers})
		if err := os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeModels(true)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath, p.Mode = root, core.ModeLeader
	db.UpsertProject(ctx, p)
	leader, _ := db.GetEmployee(ctx, "bot_leader")
	leader.ProviderID, leader.ModelID, leader.ThinkingLevel, leader.AutoCompact = "offline", "m", "off", false
	db.UpsertEmployee(ctx, leader)
	broker := permissions.New(time.Second, nil)
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: filepath.Join(dir, "private/sessions"), PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	turn := func(title, conversation string) *core.Task {
		t.Helper()
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: title, ConversationID: conversation})
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			if latest, _ := db.GetTask(ctx, task.ID); latest != nil && store.Terminal(latest.Status) {
				return latest
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("turn never settled:", title)
		return nil
	}
	first := turn("Remember the word ALPHA", "")
	if first.Status != core.TaskCompleted {
		t.Fatalf("first turn: %s %q", first.Status, first.ResultSummary)
	}
	writeModels(false) // the user deletes the provider this Bot still points at
	broken := turn("Which word did I give you? (provider gone)", first.ConversationID)
	if broken.Status != core.TaskFailed || !strings.Contains(broken.ResultSummary, "no longer configured") {
		t.Fatalf("missing provider must fail with a clear diagnosis: %s %q", broken.Status, broken.ResultSummary)
	}
	writeModels(true) // provider added back
	third := turn("Which word did I give you?", first.ConversationID)
	if third.Status != core.TaskCompleted || third.ResultSummary != "The word was ALPHA." {
		t.Fatalf("conversation must continue with its earlier history: %s %q", third.Status, third.ResultSummary)
	}
}

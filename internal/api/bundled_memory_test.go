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
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Exercises the actual bundled standalone Pi and its TypeScript extension, while
// replacing only the paid model endpoint with an isolated local SSE fixture.
func TestBundledPiMemoryToolRoundTrip(t *testing.T) {
	piPath, err := filepath.Abs("../../resources/pi-engine/pi")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(piPath); err != nil {
		t.Skip("bundled platform binary is not available")
	}
	extension, err := filepath.Abs("../../resources/extensions/control.ts")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var sawSaveResult, sawRecallResult atomic.Bool
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		request := requests.Add(1)
		if request > 3 {
			http.Error(w, "unexpected extra model call", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			chunk := map[string]any{"id": "offline-fixture", "object": "chat.completion.chunk", "created": 1, "model": "local-memory-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}}
			b, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if request == 1 {
			args, _ := json.Marshal(map[string]any{"title": "SQLite回归经验", "content": "SQLite writes use a transaction and preserve revision history.", "scope": "project", "kind": "lesson", "evidence": "local deterministic fixture; model report, not independent verification"})
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "memory-call", "type": "function", "function": map[string]any{"name": "memory_save", "arguments": string(args)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else if request == 2 {
			messages, _ := json.Marshal(body["messages"])
			if strings.Contains(string(messages), `\"verification\":\"recorded\"`) && !strings.Contains(string(messages), "review_required") {
				sawSaveResult.Store(true)
			}
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "recall-call", "type": "function", "function": map[string]any{"name": "memory_search", "arguments": `{"query":"SQLite"}`}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			messages, _ := json.Marshal(body["messages"])
			if strings.Contains(string(messages), "bot_recorded_unverified") && strings.Contains(string(messages), "SQLite writes use a transaction") {
				sawRecallResult.Store(true)
			}
			emit(map[string]any{"role": "assistant", "content": "Memory recorded and recalled autonomously; not independently verified."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	if err = os.MkdirAll(agentDir, 0700); err != nil {
		t.Fatal(err)
	}
	models := map[string]any{"providers": map[string]any{"local-memory-test": map[string]any{"api": "openai-completions", "baseUrl": modelServer.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "local-memory-fixture", "name": "Local memory fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	data, _ := json.Marshal(models)
	if err = os.WriteFile(filepath.Join(agentDir, "models.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	eng := engine.NewEngine(s, engine.Options{PiPath: piPath, AgentDir: agentDir})
	defer eng.Close(context.Background())
	task := &core.Task{ID: "standalone-memory-task", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_backend_senior", Title: "SQLite memory integration", Mode: core.ModeDirect}
	if err = s.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(10*time.Second, nil)
	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: dir})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "standalone-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: dir})
	defer cleanup()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agentDir, ExtensionPath: extension, ProviderID: "local-memory-test", ModelID: "local-memory-fixture", ThinkingLevel: "off", Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	disposition, err := client.Prompt(ctx, "Save the local regression lesson using memory_save, then retrieve it with memory_search without asking for user review. This is a deterministic offline test.")
	if err != nil || disposition != "accepted" {
		t.Fatalf("prompt: %s %v", disposition, err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := client.FinalResult(ctx)
	if err != nil || result != "Memory recorded and recalled autonomously; not independently verified." {
		t.Fatalf("final result: %q %v", result, err)
	}
	if requests.Load() != 3 || !sawSaveResult.Load() || !sawRecallResult.Load() {
		t.Fatalf("save/recall roundtrip or call budget failed: calls=%d saved=%t recalled=%t", requests.Load(), sawSaveResult.Load(), sawRecallResult.Load())
	}
	list, err := s.ListMemories(ctx, store.MemoryFilter{ProjectID: task.ProjectID, Verification: core.VerificationRecorded})
	if err != nil || len(list) != 1 {
		t.Fatalf("extension did not save memory: %v %+v (model calls=%d)", err, list, requests.Load())
	}
	m := list[0]
	if m.SourceTaskID != task.ID || m.Source != "bot" || m.TaskID != "" {
		t.Fatalf("invalid provenance: %+v", m)
	}
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "SQLite", 100)
	if err != nil {
		t.Fatal(err)
	}
	recalled := false
	for _, entry := range found {
		if entry.ID == m.ID && entry.Revision == 1 && entry.Verification == core.VerificationRecorded {
			recalled = true
		}
	}
	if !recalled {
		t.Fatal("automatically recorded fact not recalled without user confirmation")
	}
	t.Logf("bundled Pi → extension → authenticated bridge → recorded → on-demand recall passed; local model calls=%d", requests.Load())
}

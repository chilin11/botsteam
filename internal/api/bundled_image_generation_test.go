package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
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
	"botsteam/internal/imagegen"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

// Real bundled Pi + its extension, with local fake chat/image providers only.
func TestBundledPiImageGenerationSkillAndPreview(t *testing.T) {
	repo, _ := filepath.Abs("../..")
	pi := filepath.Join(repo, "resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(picture.Bytes())
	var chatCalls, imageCalls atomic.Int32
	var skillSeen, imageSeen atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/images/generations" {
			imageCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": encoded}}})
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Messages json.RawMessage `json:"messages"`
			Tools    json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if !strings.Contains(string(body.Tools), `GenerateImages`) {
			t.Error("Pi did not expose GenerateImages")
		}
		step := chatCalls.Add(1) - 1
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "image-fixture", "object": "chat.completion.chunk", "created": 1, "model": "chat-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		call := func(name, args string) {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("image-call-%d", step), "type": "function", "function": map[string]string{"name": name, "arguments": args}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		switch step {
		case 0:
			call("skill_read", `{"id":"imagegen"}`)
		case 1:
			skillSeen.Store(strings.Contains(string(body.Messages), "# Image generation and editing"))
			call("GenerateImages", `{"prompt":"A simple blue circle"}`)
		default:
			imageSeen.Store(strings.Contains(string(body.Messages), "data:image/png;base64,"+encoded))
			emit(map[string]any{"role": "assistant", "content": "Image fixture completed."}, nil)
			emit(map[string]any{}, "stop")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{DataDir: dir, Permissions: broker})
	agent := filepath.Join(dir, "agent")
	if err := piruntime.WriteModelsFile(agent, piruntime.ModelsFile{Providers: map[string]piruntime.ProviderConfig{"fixture": {API: "openai-completions", BaseURL: upstream.URL + "/v1", APIKey: "local-fixture", Models: []piruntime.ModelSpec{{ID: "chat-fixture", ContextWindow: 32768, MaxTokens: 1024}}}}}); err != nil {
		t.Fatal(err)
	}
	// Explicit image input is a fixture model capability, not inferred from its ID.
	modelBytes, err := os.ReadFile(filepath.Join(agent, "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	modelBytes = bytes.Replace(modelBytes, []byte(`"contextWindow": 32768`), []byte(`"input":["text","image"], "contextWindow":32768`), 1)
	if err = os.WriteFile(filepath.Join(agent, "models.json"), modelBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false,"retry":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = imagegen.Save(agent, imagegen.Config{ProviderID: "fixture", ModelID: "image-fixture", Protocol: imagegen.OpenAI, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/direct", strings.NewReader(`{"employee_id":"bot_frontend"}`)))
	var project core.Project
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &project) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	task := &core.Task{ID: "bundled-image-task", ProjectID: project.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Generate an image"}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateRun(ctx, &core.Run{ID: "bundled-image-run", TaskID: task.ID, EmployeeID: "bot_frontend", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	token, done := broker.Register(ctx, permissions.Run{RunID: "bundled-image-run", TaskID: task.ID, ProjectID: project.ID, EmployeeID: "bot_frontend", ToolCapabilities: []string{}})
	defer done()
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: dir, AgentDir: agent, ExtensionPath: filepath.Join(repo, "resources/extensions/control-entry.ts"), ProviderID: "fixture", ModelID: "chat-fixture", ThinkingLevel: "off", Env: map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_TOOL_CAPABILITIES": "[]", "BOTSTEAM_TOOLSET": "member", "BOTSTEAM_MCP_CONFIG": "", "BOTSTEAM_SSH_TOOLS": "", "BOTSTEAM_SYSTEM_PROMPT": "Image generation fixture. Use only the specified tools."}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Prompt(ctx, "Read imagegen and generate an image."); err != nil {
		t.Fatal(err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := client.FinalResult(ctx)
	if err != nil || result != "Image fixture completed." || !skillSeen.Load() || !imageSeen.Load() || imageCalls.Load() != 1 || chatCalls.Load() != 3 {
		t.Fatalf("result=%q err=%v skill=%t image=%t calls=%d/%d", result, err, skillSeen.Load(), imageSeen.Load(), imageCalls.Load(), chatCalls.Load())
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Type == "image_generated" {
			count++
			if strings.Contains(event.Payload, encoded) {
				t.Fatal("image bytes entered durable events")
			}
		}
	}
	if count != 1 {
		t.Fatalf("image events=%d", count)
	}
}

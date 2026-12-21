package api_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/api"
)

func TestEmployeeFastModeAPI(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{
  "providers": {
    "cpa": {
      "api": "openai-responses",
      "baseUrl": "https://relay.invalid/v1",
      "apiKey": "k",
      "models": [
        {"id": "gpt-6.2-astra"},
        {"id": "gpt-6.2-sol"},
        {"id": "gemini-4-neon-xhigh"}
      ]
    },
    "chat": {
      "api": "openai-completions",
      "baseUrl": "https://chat.invalid/v1",
      "apiKey": "k",
      "models": [{"id": "gpt-6.2-astra"}]
    },
    "claude": {
      "api": "anthropic-messages",
      "baseUrl": "https://claude.invalid",
      "apiKey": "k",
      "models": [{"id": "claude-opus-5-5"}]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "auth.json"), []byte(`{"openai-codex":{"type":"oauth","access":"a","refresh":"r","expires":9999999999999}}`), 0600); err != nil {
		t.Fatal(err)
	}
	post := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, bytes.NewReader(raw)))
		return w
	}
	type empView struct {
		ID                string `json:"id"`
		ProviderID        string `json:"provider_id"`
		ModelID           string `json:"model_id"`
		FastMode          bool   `json:"fast_mode"`
		FastModeSupported bool   `json:"fast_mode_supported"`
	}
	decodeEmp := func(t *testing.T, w *httptest.ResponseRecorder) empView {
		t.Helper()
		var out empView
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", w.Body.String(), err)
		}
		return out
	}

	// Assign GPT Responses model to architect and toggle Fast Mode on -> off.
	w := post("/api/employees/bot_architect", map[string]any{"provider_id": "cpa", "model_id": "gpt-6.2-astra"})
	if w.Code != 200 {
		t.Fatalf("assign gpt: %d %s", w.Code, w.Body.String())
	}
	if got := decodeEmp(t, w); got.FastMode || !got.FastModeSupported {
		t.Fatalf("expected supported=true fast=false, got %+v", got)
	}

	if w = post("/api/employees/bot_architect", map[string]any{"thinking_level": "invalid", "fast_mode": true}); w.Code != 400 {
		t.Fatalf("invalid thinking accepted with Fast: %s", w.Body)
	}
	if got, err := db.GetEmployee(t.Context(), "bot_architect"); err != nil || got.FastMode {
		t.Fatalf("failed patch changed Fast: %v %v", got, err)
	}
	// Non-boolean fast_mode is rejected.
	if w = post("/api/employees/bot_architect", map[string]any{"fast_mode": "yes"}); w.Code != 400 {
		t.Fatalf("non-bool fast_mode accepted: %d %s", w.Code, w.Body.String())
	}

	// Enable Fast Mode on GPT Responses Bot.
	w = post("/api/employees/bot_architect", map[string]any{"fast_mode": true})
	if w.Code != 200 {
		t.Fatalf("enable fast: %d %s", w.Code, w.Body.String())
	}
	if got := decodeEmp(t, w); !got.FastMode || !got.FastModeSupported {
		t.Fatalf("expected fast=true supported=true, got %+v", got)
	}

	// Unrelated edit preserves fast_mode.
	w = post("/api/employees/bot_architect", map[string]any{"name": "Architect Pro"})
	if w.Code != 200 || !decodeEmp(t, w).FastMode {
		t.Fatalf("unrelated edit lost fast_mode: %d %s", w.Code, w.Body.String())
	}

	// Switching to another GPT Responses model preserves fast_mode.
	w = post("/api/employees/bot_architect", map[string]any{"provider_id": "cpa", "model_id": "gpt-6.2-sol"})
	if w.Code != 200 || !decodeEmp(t, w).FastMode {
		t.Fatalf("switching to another GPT Responses model lost fast_mode: %d %s", w.Code, w.Body.String())
	}

	// Switching to a non-GPT model (Gemini on CPA or Claude) succeeds and clears fast_mode.
	w = post("/api/employees/bot_architect", map[string]any{"provider_id": "cpa", "model_id": "gemini-4-neon-xhigh"})
	if w.Code != 200 {
		t.Fatalf("switching to gemini failed: %d %s", w.Code, w.Body.String())
	}
	if got := decodeEmp(t, w); got.FastMode || got.FastModeSupported {
		t.Fatalf("gemini must clear fast_mode and be unsupported, got %+v", got)
	}

	// Non-GPT (Gemini on openai-responses) cannot enable fast_mode.
	if w = post("/api/employees/bot_architect", map[string]any{"fast_mode": true}); w.Code != 400 {
		t.Fatalf("gemini accepted fast_mode: %d %s", w.Code, w.Body.String())
	}

	// Claude cannot enable fast_mode.
	w = post("/api/employees/bot_frontend", map[string]any{"provider_id": "claude", "model_id": "claude-opus-5-5", "fast_mode": true})
	if w.Code != 400 {
		t.Fatalf("claude accepted fast_mode: %d %s", w.Code, w.Body.String())
	}

	// GPT on openai-completions (not Responses) cannot enable fast_mode.
	w = post("/api/employees/bot_reviewer", map[string]any{"provider_id": "chat", "model_id": "gpt-6.2-astra"})
	if w.Code != 200 || decodeEmp(t, w).FastModeSupported {
		t.Fatalf("completions GPT should not be fast_mode_supported: %d %s", w.Code, w.Body.String())
	}
	if w = post("/api/employees/bot_reviewer", map[string]any{"fast_mode": true}); w.Code != 400 {
		t.Fatalf("completions GPT accepted fast_mode: %d %s", w.Code, w.Body.String())
	}

	// OpenAI Codex OAuth subscription GPT CAN enable fast_mode.
	w = post("/api/employees/bot_backend_senior", map[string]any{"provider_id": "openai-codex", "model_id": "gpt-5.4", "fast_mode": true})
	if w.Code != 200 {
		t.Fatalf("codex subscription gpt fast failed: %d %s", w.Code, w.Body.String())
	}
	if got := decodeEmp(t, w); !got.FastMode || !got.FastModeSupported {
		t.Fatalf("codex subscription gpt expected fast=true supported=true, got %+v", got)
	}

	// Turning off succeeds.
	w = post("/api/employees/bot_backend_senior", map[string]any{"fast_mode": false})
	if w.Code != 200 || decodeEmp(t, w).FastMode {
		t.Fatalf("turn off failed: %d %s", w.Code, w.Body.String())
	}

	// GET /api/employees includes fast_mode and fast_mode_supported accurately.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/employees", nil))
	if w.Code != 200 {
		t.Fatalf("list employees: %d %s", w.Code, w.Body.String())
	}
	var list []empView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	byID := map[string]empView{}
	for _, e := range list {
		byID[e.ID] = e
	}
	if !byID["bot_backend_senior"].FastModeSupported || byID["bot_backend_senior"].FastMode {
		t.Fatalf("list codex bot: %+v", byID["bot_backend_senior"])
	}
	if byID["bot_architect"].FastModeSupported || byID["bot_architect"].FastMode {
		t.Fatalf("list gemini bot: %+v", byID["bot_architect"])
	}
}

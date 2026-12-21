package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/api"
)

func TestEmployeeFallbackModelAPI(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"providers":{
	  "cpa":{"api":"openai-responses","baseUrl":"https://relay.invalid/v1","apiKey":"k","models":[{"id":"gpt-6.2-astra"},{"id":"gpt-6.2-sol"}]},
	  "claude":{"api":"anthropic-messages","baseUrl":"https://claude.invalid","apiKey":"k","models":[{"id":"claude-opus-5-5"}]}}}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	type view struct {
		ID, ProviderID, ModelID, FallbackProviderID, FallbackModelID string
		FallbackFastMode, FallbackFastSupported                      bool
		Legacy                                                       *string
	}
	send := func(path, body string, status int) view {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("POST %s %s: got %d %s, want %d", path, body, w.Code, w.Body.String(), status)
		}
		var raw struct {
			ID                    string  `json:"id"`
			ProviderID            string  `json:"provider_id"`
			ModelID               string  `json:"model_id"`
			FallbackProviderID    string  `json:"fallback_provider_id"`
			FallbackModelID       string  `json:"fallback_model_id"`
			FallbackFastMode      bool    `json:"fallback_fast_mode"`
			FallbackFastSupported bool    `json:"fallback_fast_mode_supported"`
			Legacy                *string `json:"fallback_employee_id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &raw)
		return view{raw.ID, raw.ProviderID, raw.ModelID, raw.FallbackProviderID, raw.FallbackModelID, raw.FallbackFastMode, raw.FallbackFastSupported, raw.Legacy}
	}
	const bot = "/api/employees/bot_architect"
	send(bot, `{"provider_id":"claude","model_id":"claude-opus-5-5","instructions":"keep"}`, 200)
	got := send(bot, `{"fallback_provider_id":"cpa","fallback_model_id":"gpt-6.2-astra","fallback_fast_mode":true}`, 200)
	if got.FallbackProviderID != "cpa" || got.FallbackModelID != "gpt-6.2-astra" || !got.FallbackFastMode || !got.FallbackFastSupported || got.Legacy != nil {
		t.Fatalf("saved fallback: %+v", got)
	}
	if got = send(bot, `{"name":"renamed"}`, 200); got.FallbackModelID != "gpt-6.2-astra" || !got.FallbackFastMode {
		t.Fatalf("partial update dropped fallback: %+v", got)
	}
	for _, invalid := range []string{
		`{"fallback_employee_id":"bot_frontend"}`,                                 // retired: fallback is now a model
		`{"fallback_employee_id":""}`,                                             // any legacy write is explicit, never silently ignored
		`{"fallback_provider_id":"cpa"}`,                                          // both or neither
		`{"fallback_model_id":"gpt-6.2-sol"}`,                                     // both or neither
		`{"fallback_provider_id":"cpa","fallback_model_id":"missing"}`,            // not in /api/models
		`{"fallback_provider_id":"claude","fallback_model_id":"claude-opus-5-5"}`, // equals primary
		`{"fallback_provider_id":null,"fallback_model_id":null}`,
		`{"fallback_provider_id":"claude","fallback_model_id":"x","instructions":"invalid"}`,
		`{"fallback_fast_mode":"yes"}`,
	} {
		send(bot, invalid, 400)
	}
	// Fast only for a GPT Responses fallback model.
	if got = send(bot, `{"fallback_fast_mode":false}`, 200); got.FallbackFastMode || !got.FallbackFastSupported || got.FallbackModelID != "gpt-6.2-astra" {
		t.Fatalf("toggle must not replace the fallback pair or hide its capability: %+v", got)
	}
	send(bot, `{"fallback_provider_id":"cpa","fallback_model_id":"gpt-6.2-sol","fallback_fast_mode":false}`, 200)
	coordinator := "/api/employees/bot_leader"
	if got := send(coordinator, `{"provider_id":"antigravity-acp","model_id":"gemini"}`, 200); got.ProviderID != "antigravity-acp" || got.ModelID != "gemini" {
		t.Fatalf("coordinator ACP default not saved: %+v", got)
	}
	send(coordinator, `{"provider_id":"cpa","model_id":"gpt-6.2-astra"}`, 200)
	send(coordinator, `{"fallback_provider_id":"antigravity-acp","fallback_model_id":"gemini"}`, 400)
	send(coordinator, `{"fallback_provider_id":"claude","fallback_model_id":"claude-opus-5-5","fallback_fast_mode":true}`, 400)
	if got = send(coordinator, `{"fallback_provider_id":"claude","fallback_model_id":"claude-opus-5-5"}`, 200); got.FallbackModelID != "claude-opus-5-5" || got.FallbackFastSupported {
		t.Fatalf("the Coordinator may have a fallback model: %+v", got)
	}
	// Making the old fallback the primary leaves nothing to fall back to.
	if got = send(coordinator, `{"provider_id":"claude","model_id":"claude-opus-5-5"}`, 200); got.FallbackProviderID != "" || got.FallbackModelID != "" {
		t.Fatalf("primary == fallback kept: %+v", got)
	}
	stored, err := db.GetEmployee(t.Context(), "bot_architect")
	if err != nil || stored.Instructions != "keep" || stored.FallbackModelID != "gpt-6.2-sol" || stored.FallbackFastMode {
		t.Fatalf("invalid patches modified the profile: %+v %v", stored, err)
	}
	if got = send(bot, `{"fallback_provider_id":"","fallback_model_id":"","fallback_fast_mode":false}`, 200); got.FallbackProviderID != "" || got.FallbackFastMode {
		t.Fatalf("Off: %+v", got)
	}
	send(bot, `{"fallback_fast_mode":true}`, 400) // no fallback model to apply it to
}

func TestEmployeeThinkingLevels(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	agent := filepath.Join(dir, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"providers":{"a":{"models":[{"id":"same","reasoning":true,"botsteam":{"thinkingLevel":"high"}},{"id":"plain","reasoning":false}]},"b":{"models":[{"id":"same","reasoning":true,"thinkingLevelMap":{"off":null,"high":null},"botsteam":{"thinkingLevel":"low"}}]}}}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	const path = "/api/employees/thinking-test"
	send := func(method, url, body string, status int, primary, fallback string) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, url, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		if status >= 400 {
			return
		}
		var view map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view["thinking_level"] != primary || view["fallback_thinking_level"] != fallback {
			t.Fatalf("%s: %v %s", body, err, w.Body)
		}
	}
	send("POST", "/api/employees", `{"id":"thinking-test","provider_id":"a","model_id":"same","thinking_level":"unknown"}`, 400, "", "")
	send("POST", "/api/employees", `{"id":"thinking-test","provider_id":"a","model_id":"same","fallback_provider_id":"b","fallback_model_id":"same","fallback_thinking_level":"medium"}`, 201, "high", "medium")
	for _, bad := range []string{`{"thinking_level":null}`, `{"thinking_level":1}`, `{"thinking_level":"max"}`, `{"fallback_thinking_level":null}`, `{"fallback_thinking_level":false}`, `{"fallback_thinking_level":"high"}`, `{"fallback_thinking_level":"off"}`, `{"fallback_provider_id":"","fallback_model_id":"","fallback_thinking_level":"medium"}`, `{"provider_id":"b","fallback_thinking_level":"medium"}`} {
		send("PUT", path, bad, 400, "", "")
	}
	send("PUT", path, `{"name":"keep","fallback_provider_id":"b","fallback_model_id":"same"}`, 200, "high", "medium")
	send("POST", path, `{"thinking_level":"low","fallback_thinking_level":""}`, 200, "low", "")
	send("POST", path, `{"thinking_level":"","fallback_thinking_level":"low"}`, 200, "high", "low")
	send("POST", path, `{"fallback_provider_id":"a","fallback_model_id":"plain"}`, 200, "high", "")
	send("POST", path, `{"fallback_thinking_level":"off"}`, 200, "high", "off")
	send("PUT", path, `{"provider_id":"b","enabled":false}`, 200, "low", "off")
	send("PUT", path, `{"provider_id":"a","model_id":"plain"}`, 200, "off", "")
	send("PUT", path, `{"fallback_thinking_level":"off"}`, 400, "", "")
	send("POST", path, `{"provider_id":"antigravity-acp","model_id":"mock","thinking_level":"high"}`, 400, "", "")
	send("POST", path, `{"provider_id":"antigravity-acp","model_id":"mock","thinking_level":""}`, 200, "off", "")
	send("PUT", path, `{"provider_id":"missing","model_id":"mock","thinking_level":"mock"}`, 200, "mock", "")
}

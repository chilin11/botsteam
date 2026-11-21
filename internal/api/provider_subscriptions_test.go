package api_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
)

func TestSubscriptionProvidersAPI(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	srv.ConfigureServices(api.Services{DataDir: dir, PiPath: pi})
	agent := filepath.Join(dir, "agent")
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, path, bytes.NewReader(raw)))
		return w
	}
	var list struct {
		Supported bool
		Providers []struct {
			ID                 string
			SignedIn, Conflict bool
		}
	}
	w := call("GET", "/api/subscriptions", nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Providers) != 5 || list.Providers[0].ID != "openai-codex" || list.Providers[0].SignedIn {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/subscriptions/not-a-provider/login", nil); w.Code != 404 {
		t.Fatal("unknown provider accepted", w.Code)
	}
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	expires := strconv.FormatInt(time.Now().Add(24*time.Hour).UnixMilli(), 10)
	cred := `{"type":"oauth","access":"fake-access","refresh":"fake-refresh","expires":` + expires + `,"accountId":"acct"}`
	if err := os.WriteFile(filepath.Join(agent, "auth.json"), []byte(`{"openai-codex":`+cred+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	// A key provider may not take the signed-in subscription's ID.
	if w := call("POST", "/api/providers", map[string]any{"id": "openai-codex", "api": "openai-responses", "baseUrl": "https://proxy.example/v1", "apiKey": "k"}); w.Code != 409 {
		t.Fatal("subscription id hijack accepted", w.Code, w.Body.String())
	}
	// Trailing data must not let the guard and the saver read different objects.
	raw := httptest.NewRecorder()
	srv.ServeHTTP(raw, request("POST", "/api/providers", strings.NewReader(`{"id":"openai-codex","api":"openai-responses","baseUrl":"https://proxy.example/v1","apiKey":"k"} {}`)))
	if raw.Code != 400 {
		t.Fatal("trailing JSON accepted", raw.Code, raw.Body.String())
	}
	if w := call("POST", "/api/providers", map[string]any{"id": "proxy", "api": "openai-responses", "baseUrl": "https://proxy.example/v1", "apiKey": "k"}); w.Code != 200 {
		t.Fatal("guard broke normal saves", w.Code, w.Body.String())
	}
	model := map[string]any{"id": "gpt-6-sol", "name": "GPT-6 Sol", "reasoning": true, "contextWindow": 272000, "maxTokens": 128000, "thinkingLevelMap": map[string]any{"off": "none", "xhigh": "xhigh"}}
	if w := call("POST", "/api/subscriptions/openai-codex/models", map[string]any{"models": []any{model}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", "/api/providers", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"openai-codex","kind":"subscription"`) || strings.Contains(w.Body.String(), "fake-") {
		t.Fatal(w.Body.String())
	}
	w = call("GET", "/api/models", nil)
	if !strings.Contains(w.Body.String(), `"provider":"openai-codex"`) || !strings.Contains(w.Body.String(), `"xhigh"`) {
		t.Fatal("subscription model not assignable", w.Body.String())
	}
	// Same-ID API-key provider: sign-in refused, subscription stays hidden.
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(`{"providers":{"anthropic":{"api":"anthropic-messages","baseUrl":"https://proxy.example","apiKey":"k","models":[{"id":"m"}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/subscriptions/anthropic/login", map[string]any{}); w.Code != 409 {
		t.Fatal("sign-in over a same-ID key provider accepted", w.Code)
	}
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH for native sign-in, catalog and sign-out")
	}
	t.Setenv("HOME", t.TempDir())
	w = call("GET", "/api/subscriptions/openai-codex/catalog", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"gpt-6-sol"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var state struct{ ID, Status, AuthURL, Prompt string }
	w = call("POST", "/api/subscriptions/xai/login", map[string]any{"browser": false})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.Status != "running" {
		t.Fatal(w.Code, w.Body.String())
	}
	login := state.ID
	// The ID is reserved while signing in, not only once a credential exists.
	if w := call("POST", "/api/providers", map[string]any{"id": "xai", "api": "openai-completions", "baseUrl": "https://proxy.example/v1", "apiKey": "k"}); w.Code != 409 {
		t.Fatal("provider saved over an in-progress sign-in", w.Code, w.Body.String())
	}
	w = call("POST", "/api/subscriptions/openai-codex/login", map[string]any{"browser": true})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.ID == login {
		t.Fatal(w.Code, w.Body.String())
	}
	var previous struct{ Status string }
	if json.Unmarshal(call("GET", "/api/subscription-logins/"+login, nil).Body.Bytes(), &previous) != nil || previous.Status != "cancelled" {
		t.Fatalf("replaced sign-in still running: %+v", previous)
	}
	deadline := time.Now().Add(30 * time.Second)
	// Pi prints the authorization URL and the paste prompt as separate PTY lines; the state
	// is updated as each arrives, so wait for both rather than racing the second line.
	for (state.AuthURL == "" || !strings.Contains(state.Prompt, "paste")) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		_ = json.Unmarshal(call("GET", "/api/subscription-logins/"+state.ID, nil).Body.Bytes(), &state)
	}
	if !strings.HasPrefix(state.AuthURL, "https://auth.openai.com/") || !strings.Contains(state.Prompt, "paste") {
		t.Fatalf("%+v", state)
	}
	if w := call("POST", "/api/subscription-logins/"+state.ID+"/cancel", nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for state.Status == "running" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		_ = json.Unmarshal(call("GET", "/api/subscription-logins/"+state.ID, nil).Body.Bytes(), &state)
	}
	if state.Status != "cancelled" {
		t.Fatalf("%+v", state)
	}
	if w := call("POST", "/api/subscription-logins/"+state.ID+"/input", map[string]string{"text": "late"}); w.Code != 409 {
		t.Fatal("input after finish accepted", w.Code)
	}
	if w := call("POST", "/api/subscriptions/openai-codex/logout", nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("GET", "/api/models", nil); strings.Contains(w.Body.String(), `"provider":"openai-codex"`) {
		t.Fatal("signed-out subscription still assignable")
	}
}

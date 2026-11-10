package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"botsteam/internal/api"
)

func TestImageModelCatalogUsesSavedProviderWithoutEnablingChatModels(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer image-catalog-fixture-secret" {
			t.Error("catalog did not use the saved provider")
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"chat-fixture","thinkingLevelMap":{"xhigh":"xhigh"}},{"id":"gpt-image-2.6-sunburst","headers":{"Authorization":"private-upstream-secret"}},{"id":"custom-image-alias"}]}`))
	}))
	defer upstream.Close()
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: data})
	call := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		return w
	}
	provider, _ := json.Marshal(map[string]any{"id": "fixture", "api": "openai-responses", "baseUrl": upstream.URL + "/v1/responses", "apiKey": "image-catalog-fixture-secret", "models": []any{map[string]string{"id": "chat-fixture"}}})
	if w := call("/api/providers", string(provider)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	before, err := os.ReadFile(filepath.Join(data, "agent/models.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := call("/api/image-generation/models", `{"provider_id":"fixture","protocol":"openai-images"}`)
	if w.Code != 200 || calls.Load() != 1 {
		t.Fatal(w.Code, calls.Load(), w.Body.String())
	}
	for _, private := range []string{"secret", "baseUrl", "apiKey", "headers", "thinkingLevelMap", "xhigh"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("non-image metadata leaked", w.Body.String())
		}
	}
	var response struct {
		Models []struct {
			ID           string `json:"id"`
			Capabilities struct {
				ThinkingLevels []string `json:"thinking_levels"`
			} `json:"capabilities"`
		} `json:"models"`
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Models) != 3 || response.Models[0].ID == "chat-fixture" {
		t.Fatal("missing unselected image models or candidate ranking", w.Body.String())
	}
	for _, model := range response.Models {
		if model.ID == "gpt-image-2.6-sunburst" && strings.Join(model.Capabilities.ThinkingLevels, "/") != "low/medium/high" {
			t.Fatal("missing image complexity levels")
		}
		if model.ID == "chat-fixture" && len(model.Capabilities.ThinkingLevels) != 0 {
			t.Fatal("chat thinking became image thinking")
		}
	}
	after, _ := os.ReadFile(filepath.Join(data, "agent/models.json"))
	if string(before) != string(after) {
		t.Fatal("image discovery changed chat configuration")
	}
	if _, err := os.Stat(filepath.Join(data, "agent/image-generation.json")); !os.IsNotExist(err) {
		t.Fatal("catalog read wrote an image default")
	}
	if w := call("/api/image-generation/models", `{"provider_id":"missing","protocol":"openai-images"}`); w.Code != 400 || calls.Load() != 1 {
		t.Fatal("unknown provider reached network")
	}
	if w := call("/api/image-generation/models", `{"provider_id":"fixture","protocol":"openai-responses"}`); w.Code != 400 || calls.Load() != 1 {
		t.Fatal("chat protocol accepted as image protocol")
	}
	config := `{"provider_id":"fixture","model_id":"gpt-image-2.6-sunburst","protocol":"openai-images","thinking_level":"xhigh","revision":0}`
	if w := call("/api/image-generation", config); w.Code != 400 || calls.Load() != 1 {
		t.Fatal("invalid image thinking accepted or spent generation credits")
	}
	config = strings.Replace(config, "xhigh", "medium", 1)
	if w := call("/api/image-generation", config); w.Code != 200 || !strings.Contains(w.Body.String(), `"thinking_level":"medium"`) || !strings.Contains(w.Body.String(), `"thinking_parameter":"complexity"`) || calls.Load() != 1 {
		t.Fatal("image level not saved independently", w.Code, w.Body.String())
	}
}

func TestImageModelCatalogGeminiAuthAndFailurePrivacy(t *testing.T) {
	var fail atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != "image-google-fixture-secret" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
			t.Error("wrong Gemini catalog/authentication")
		}
		if fail.Load() {
			http.Error(w, "private-upstream-secret", 401)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-3.1-flash-image","displayName":"Flash Image","supportedGenerationMethods":["generateContent"]}]}`))
	}))
	defer upstream.Close()
	srv, db, request := setupTestServer(t)
	defer db.Close()
	srv.ConfigureServices(api.Services{DataDir: t.TempDir()})
	call := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		return w
	}
	provider, _ := json.Marshal(map[string]any{"id": "google", "api": "google-generative-ai", "baseUrl": upstream.URL + "/v1beta", "apiKey": "image-google-fixture-secret"})
	if w := call("/api/providers", string(provider)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	body := `{"provider_id":"google","protocol":"google-generative-ai"}`
	if w := call("/api/image-generation/models", body); w.Code != 200 || !strings.Contains(w.Body.String(), `"thinking_levels":["minimal","high"]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	fail.Store(true)
	if w := call("/api/image-generation/models", body); w.Code != 502 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("failed catalog leaked provider response", w.Code, w.Body.String())
	}
}

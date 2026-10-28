package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/piruntime"
)

func TestManagedModelMetadataAndExplicitGatewayAuth(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer local-fixture-key" || r.Header.Get("x-api-key") != "" {
			t.Error("saved gateway auth not used")
		}
		fmt.Fprint(w, `{"data":[{"id":"claude-fixture"}]}`)
	}))
	defer upstream.Close()
	post := func(path string, data any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(data)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, bytes.NewReader(raw)))
		return w
	}
	draft := map[string]any{"id": "gateway", "api": "anthropic-messages", "baseUrl": upstream.URL, "apiKey": "local-fixture-key", "authHeader": true, "models": []map[string]any{{"id": "claude-fixture", "reasoning": true, "contextWindow": 200000, "maxTokens": 8192, "botsteam": map[string]string{"thinkingLevel": "high"}}}}
	if w := post("/api/providers", draft); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	draft["apiKey"] = ""
	if w := post("/api/providers/test", draft); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	mf, err := piruntime.ReadModelsFile(filepath.Join(dir, "agent"))
	if err != nil || mf.Providers["gateway"].AuthHeader == nil || !*mf.Providers["gateway"].AuthHeader {
		t.Fatal("auth option not persisted", err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/models", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"defaultThinkingLevel":"high"`) || !strings.Contains(w.Body.String(), `"contextWindow":200000`) {
		t.Fatal(w.Code, w.Body.String())
	}
	draft["baseUrl"] = upstream.URL + "/other"
	if w := post("/api/providers", draft); w.Code != 400 {
		t.Fatal("saved secret retained across changed endpoint", w.Code)
	}
	draft["baseUrl"] = upstream.URL
	draft["models"] = []map[string]any{{"id": "bad", "contextWindow": 1000, "maxTokens": 2000}}
	if w := post("/api/providers", draft); w.Code != 400 {
		t.Fatal("invalid output/context accepted", w.Code)
	}
	draft["models"] = []map[string]any{}
	if w := post("/api/providers", draft); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	mf, _ = piruntime.ReadModelsFile(filepath.Join(dir, "agent"))
	if len(mf.Providers["gateway"].Models) != 0 {
		t.Fatal("select none was not saved")
	}
}

func TestAnthropicDiscoveryThroughSettingsAPI(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantText   string
		wantCalls  int
	}{
		{"official catalog", 200, `{"data":[{"id":"claude-fixture","display_name":"Claude Fixture"}],"has_more":false}`, 200, `"name":"Claude Fixture"`, 1},
		{"invalid key", 401, `{"error":{"message":"private-fixture-secret"}}`, 400, "HTTP 401", 1},
		{"no catalog", 404, `{"error":{"message":"not found"}}`, 400, "add model IDs manually", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, db, request := setupTestServer(t)
			defer db.Close()
			srv.ConfigureServices(api.Services{DataDir: t.TempDir()})
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || (r.URL.Path != "/v1/models" && r.URL.Path != "/models") {
					t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("x-api-key") != "private-fixture-secret" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("Authorization") != "" {
					t.Error("incorrect official Anthropic authentication")
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer upstream.Close()
			raw, _ := json.Marshal(map[string]any{"id": "anthropic", "api": "anthropic-messages", "baseUrl": upstream.URL, "apiKey": "private-fixture-secret", "authHeader": false})
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, request("POST", "/api/providers/test", bytes.NewReader(raw)))
			if w.Code != test.wantStatus || calls != test.wantCalls || !strings.Contains(w.Body.String(), test.wantText) || strings.Contains(w.Body.String(), "private-fixture-secret") {
				t.Fatalf("status=%d calls=%d response=%s", w.Code, calls, w.Body.String())
			}
			providers := httptest.NewRecorder()
			srv.ServeHTTP(providers, request("GET", "/api/providers", nil))
			if providers.Code != 200 || strings.TrimSpace(providers.Body.String()) != "[]" {
				t.Fatal("model discovery unexpectedly saved provider selections", providers.Code, providers.Body.String())
			}
		})
	}
}

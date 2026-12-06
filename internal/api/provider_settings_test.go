package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/piruntime"
)

func TestProviderSettingsProtocolAndCredentialReuse(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	var auth, key, version string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		auth, key, version = r.Header.Get("Authorization"), r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
	}))
	defer upstream.Close()
	call := func(endpoint string, data any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(data)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", endpoint, bytes.NewReader(body)))
		return w
	}
	for _, protocol := range []string{"openai-responses", "anthropic-messages"} {
		t.Run(protocol, func(t *testing.T) {
			saved := map[string]any{"id": protocol, "api": protocol, "baseUrl": upstream.URL + "/v1", "apiKey": "tiny", "models": []map[string]any{{"id": "model-a", "contextWindow": 128000}}}
			if w := call("/api/providers", saved); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			mf, err := piruntime.ReadModelsFile(filepath.Join(dir, "agent"))
			if err != nil || mf.Providers[protocol].API != protocol {
				t.Fatalf("selected protocol was not saved: %v", err)
			}
			// The UI submits a blank key when editing or discovering a saved provider.
			saved["apiKey"] = ""
			if w := call("/api/providers", saved); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			if w := call("/api/providers/test", saved); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			if protocol == "anthropic-messages" {
				if key != "tiny" || version != "2023-06-01" || auth != "" {
					t.Fatalf("wrong Anthropic authentication")
				}
			} else if auth != "Bearer tiny" {
				t.Fatalf("saved key was not reused")
			}
		})
	}
	// Updating one connection's protocol must never mutate another provider.
	changed := map[string]any{"id": "openai-responses", "api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "replacement", "models": []map[string]any{{"id": "model-a"}}}
	if w := call("/api/providers", changed); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	mf, err := piruntime.ReadModelsFile(filepath.Join(dir, "agent"))
	if err != nil || mf.Providers["openai-responses"].API != "openai-completions" || mf.Providers["anthropic-messages"].API != "anthropic-messages" || mf.Providers["anthropic-messages"].APIKey != "tiny" {
		t.Fatal("provider protocols or credentials crossed IDs", err)
	}
	// Restore this fixture for the discovery assertions below.
	changed["api"] = "openai-responses"
	changed["apiKey"] = "tiny"
	if w := call("/api/providers", changed); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/providers", nil))
	if strings.Contains(w.Body.String(), "tiny") {
		t.Fatal("short API key leaked")
	}
	// A stored key is never sent to a changed endpoint by a discovery request.
	w = call("/api/providers/test", map[string]any{"id": "openai-responses", "api": "openai-responses", "baseUrl": upstream.URL + "/v1/", "apiKey": ""})
	if w.Code != 200 || auth != "Bearer tiny" {
		t.Fatal("equivalent trailing slash should retain the key")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("stored credential leaked to changed endpoint")
		}
		w.Write([]byte(`{"data":[{"id":"other"}]}`))
	}))
	defer other.Close()
	w = call("/api/providers/test", map[string]any{"id": "openai-responses", "api": "openai-responses", "baseUrl": other.URL + "/v1", "apiKey": ""})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}

func TestProviderDiscoveryHonorsCancellationAndUnsupportedProtocols(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("canceled discovery reached server") }))
	defer upstream.Close()
	if _, err := piruntime.ProbeModelsWithAuth(ctx, "openai-completions", upstream.URL, "", false); err == nil {
		t.Fatal("canceled request succeeded")
	}
	if _, err := piruntime.ProbeModelsWithAuth(context.Background(), "unsupported", upstream.URL, "", false); err == nil {
		t.Fatal("unsupported protocol guessed")
	}
}

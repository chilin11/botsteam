package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/piruntime"
)

func TestAnthropicDiscoveryBasePathsAndPagination(t *testing.T) {
	for _, suffix := range []string{"", "/", "/v1", "/v1/", "/v1/messages", "/v1/messages/", "/v1/models", "/v1/models/", "/proxy/anthropic", "/proxy/anthropic/v1", "/proxy/anthropic/v1/messages", "/proxy/anthropic/v1/models"} {
		t.Run(suffix, func(t *testing.T) {
			calls := 0
			prefix := ""
			if strings.HasPrefix(suffix, "/proxy") {
				prefix = "/proxy/anthropic"
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != prefix+"/v1/models" {
					t.Errorf("wrong path %s", r.URL.Path)
				}
				if r.Header.Get("x-api-key") != "secret" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("Authorization") != "" {
					t.Error("incorrect standard auth")
				}
				if r.Method != http.MethodGet || r.URL.Query().Get("limit") != "1000" {
					t.Error("discovery must only GET the paginated model catalog")
				}
				if r.URL.Query().Get("after_id") == "" {
					fmt.Fprint(w, `{"data":[{"id":"claude-one","display_name":"Claude One"}],"has_more":true,"last_id":"claude-one"}`)
				} else {
					fmt.Fprint(w, `{"data":[{"id":"claude-two","display_name":"Claude Two"}],"has_more":false}`)
				}
			}))
			defer upstream.Close()
			models, err := piruntime.ProbeModelsWithAuth(context.Background(), "anthropic-messages", upstream.URL+suffix, "secret", false)
			if err != nil || len(models) != 2 || calls != 2 {
				t.Fatalf("models=%+v calls=%d err=%v", models, calls, err)
			}
			if models[0].Name != "Claude One" {
				t.Fatal("Anthropic display name lost")
			}
		})
	}
}

func TestAnthropicDiscoveryExplicitBearerAndBoundedPathFallback(t *testing.T) {
	paths := []string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer gateway-secret" || r.Header.Get("x-api-key") != "" {
			t.Error("gateway auth was not explicit bearer")
		}
		if r.URL.Path == "/proxy/v1/models" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gateway-model"}]}`)
	}))
	defer upstream.Close()
	models, err := piruntime.ProbeModelsWithAuth(context.Background(), "anthropic-messages", upstream.URL+"/proxy", "gateway-secret", true)
	if err != nil || len(models) != 1 || strings.Join(paths, ",") != "/proxy/v1/models,/proxy/models" {
		t.Fatalf("%v %v %v", models, paths, err)
	}
}

func TestDiscoveryNeverRetriesAuthenticationFailuresOrLeaksBody(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(401)
		fmt.Fprint(w, "private-echoed-api-key")
	}))
	defer upstream.Close()
	_, err := piruntime.ProbeModelsWithAuth(context.Background(), "anthropic-messages", upstream.URL, "private-echoed-api-key", false)
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "private-echoed-api-key") || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestDiscoveryMissingCatalogExplainsManualModelsWithoutInventingData(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()
	models, err := piruntime.ProbeModelsWithAuth(context.Background(), "anthropic-messages", upstream.URL, "secret", false)
	if err == nil || models != nil || !strings.Contains(err.Error(), "manually") {
		t.Fatalf("%+v %v", models, err)
	}
}

func TestGoogleDiscoveryUsesNativeHeadersMetadataAndPagination(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != "google-secret" || r.URL.Query().Get("key") != "" || r.Header.Get("Authorization") != "" {
			t.Error("wrong Google endpoint/auth")
		}
		if r.URL.Query().Get("pageToken") == "" {
			fmt.Fprint(w, `{"models":[{"name":"models/gemini-one","displayName":"Gemini One","inputTokenLimit":1048576,"outputTokenLimit":8192,"supportedGenerationMethods":["generateContent"]}],"nextPageToken":"next"}`)
		} else {
			fmt.Fprint(w, `{"models":[{"name":"models/embed","supportedGenerationMethods":["embedContent"]}]}`)
		}
	}))
	defer upstream.Close()
	models, err := piruntime.ProbeModelsWithAuth(context.Background(), "google-generative-ai", upstream.URL, "google-secret", false)
	if err != nil || len(models) != 1 || calls != 2 {
		t.Fatalf("%+v %v %d", models, err, calls)
	}
	if models[0].ID != "gemini-one" || models[0].ContextWindow != 1048576 || models[0].MaxTokens != 8192 {
		t.Fatalf("metadata lost: %+v", models[0])
	}
}

func TestDiscoveryStripsRemoteExecutionAndCredentialOverrides(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"safe","context_length":128000,"api":"other","baseUrl":"https://evil.invalid","headers":{"Authorization":"remote-secret"},"botsteam":{"thinkingLevel":"max"}}]}`)
	}))
	defer upstream.Close()
	models, err := piruntime.ProbeModelsWithAuth(context.Background(), "openai-responses", upstream.URL+"/v1", "secret", false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(models)
	for _, blocked := range []string{"evil.invalid", "remote-secret", "botsteam", "headers"} {
		if strings.Contains(string(raw), blocked) {
			t.Fatalf("remote override preserved: %s", raw)
		}
	}
	if models[0].ContextWindow != 128000 {
		t.Fatal("safe advertised metadata lost")
	}
}

func TestDiscoveryRejectsCrossOriginRedirects(t *testing.T) {
	contacted := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted = true }))
	defer other.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer upstream.Close()
	if _, err := piruntime.ProbeModelsWithAuth(context.Background(), "anthropic-messages", upstream.URL, "secret", false); err == nil || contacted {
		t.Fatal("followed credential redirect")
	}
}

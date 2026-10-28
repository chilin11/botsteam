package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func TestProviderManagementEndpoints(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Mock upstream /models probe server
	probeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if auth != "Bearer test-key" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"probe-model-1"},{"id":"probe-model-2"}]}`)
	}))
	defer probeServer.Close()

	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	eng := engine.NewEngine(s, engine.Options{AgentDir: agentDir})
	defer eng.Close(context.Background())

	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{DataDir: dir})
	newReq := func(method, path string, body []byte) *http.Request {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(body))
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.RemoteAddr = "127.0.0.1:12345"
		r.Host = "127.0.0.1:8099"
		r.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		return r
	}

	// 1. Probe remote models
	probeReq, _ := json.Marshal(map[string]string{
		"api":     "openai-completions",
		"baseUrl": probeServer.URL + "/v1",
		"apiKey":  "test-key",
	})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, newReq("POST", "/api/providers/test", probeReq))
	if rec.Code != 200 {
		t.Fatalf("probe failed (%d): %s", rec.Code, rec.Body.String())
	}
	var probeResp struct {
		OK     bool `json:"ok"`
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &probeResp); err != nil || len(probeResp.Models) != 2 {
		t.Fatalf("unexpected probe response: %s", rec.Body.String())
	}

	// 2. Save new provider
	saveReq, _ := json.Marshal(map[string]any{
		"id":      "test-vendor",
		"api":     "openai-completions",
		"baseUrl": probeServer.URL + "/v1",
		"apiKey":  "sk-test-secret-123456",
		"models": []map[string]string{
			{"id": "probe-model-1", "name": "Probe Model 1"},
		},
	})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, newReq("POST", "/api/providers", saveReq))
	if rec.Code != 200 {
		t.Fatalf("save provider failed (%d): %s", rec.Code, rec.Body.String())
	}

	// 3. List providers (key must be masked)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, newReq("GET", "/api/providers", nil))
	if rec.Code != 200 {
		t.Fatalf("list providers failed (%d): %s", rec.Code, rec.Body.String())
	}
	var listResp []struct {
		ID     string `json:"id"`
		APIKey string `json:"apiKey"`
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp) != 1 {
		t.Fatalf("unexpected list providers response: %s", rec.Body.String())
	}
	if listResp[0].ID != "test-vendor" || listResp[0].APIKey != "••••••••" || len(listResp[0].Models) != 1 {
		t.Fatalf("provider view improper or secret leaked: %+v", listResp[0])
	}

	// 4. Delete provider
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, newReq("DELETE", "/api/providers/test-vendor", nil))
	if rec.Code != 200 {
		t.Fatalf("delete provider failed (%d): %s", rec.Code, rec.Body.String())
	}

	// 5. Verify deleted
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, newReq("GET", "/api/providers", nil))
	if rec.Code != 200 {
		t.Fatalf("list providers after delete failed (%d): %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp) != 0 {
		t.Fatalf("expected no providers after deletion: %s", rec.Body.String())
	}
}

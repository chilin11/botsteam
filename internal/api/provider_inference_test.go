package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"botsteam/internal/api"
)

func TestProviderInferenceCheck(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	srv.ConfigureServices(api.Services{DataDir: t.TempDir()})
	const key = "private-fixture-key"
	post := func(path string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, bytes.NewReader(raw)))
		if strings.Contains(w.Body.String(), "private-fixture") {
			t.Fatal("check exposed credential or provider output")
		}
		return w
	}
	const check = "/api/providers/test-inference"
	for _, tc := range []struct{ api, base, path, header, auth, limit, reply string }{
		{"openai-completions", "/v1/", "/v1/chat/completions", "Authorization", "Bearer " + key, "max_tokens", `{"choices":[{"message":{"content":"OK"}}]}`},
		{"openai-responses", "/v1", "/v1/responses", "Authorization", "Bearer " + key, "max_output_tokens", `{"output":[{"type":"reasoning"},{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`},
		{"anthropic-messages", "", "/v1/messages", "x-api-key", key, "max_tokens", `{"content":[{"type":"text","text":"OK"}]}`},
		{"anthropic-messages", "/v1", "/v1/messages", "Authorization", "Bearer " + key, "max_tokens", `{"content":[{"type":"text","text":"OK"}]}`},
		{"google-generative-ai", "/v1beta", "/v1beta/models/sample:generateContent", "x-goog-api-key", key, "maxOutputTokens", `{"candidates":[{"content":{"parts":[{"text":"OK"}]}}]}`},
	} {
		t.Run(tc.api+tc.header, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.RequestURI() != tc.path || r.Header.Get(tc.header) != tc.auth {
					t.Error("wrong route or credentials")
				}
				for _, name := range []string{"Authorization", "x-api-key", "x-goog-api-key"} {
					if name != tc.header && r.Header.Get(name) != "" {
						t.Error("unexpected auth fallback")
					}
				}
				data, _ := io.ReadAll(r.Body)
				raw := string(data)
				if !strings.Contains(raw, `"`+tc.limit+`":64`) || strings.Count(raw, "Reply with OK.") != 1 || strings.Contains(raw, "private-fixture") || strings.Contains(raw, "tools") || tc.api != "google-generative-ai" && !strings.Contains(raw, `"model":"sample"`) {
					t.Error("unexpected prompt or budget")
				}
				fmt.Fprint(w, tc.reply)
			}))
			defer upstream.Close()
			draft := map[string]any{"id": "sample", "api": tc.api, "baseUrl": upstream.URL + tc.base, "apiKey": key, "authHeader": tc.header == "Authorization", "model": "sample", "confirmed": true}
			w := post(check, draft)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || calls.Load() != 1 {
				t.Fatal(w.Code, w.Body.String(), calls.Load())
			}
		})
	}
	list := httptest.NewRecorder()
	srv.ServeHTTP(list, request("GET", "/api/providers", nil))
	if strings.TrimSpace(list.Body.String()) != "[]" {
		t.Fatal("inference check persisted settings")
	}
	var calls, forwarded atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("stored key forwarded")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"private-fixture-body"}}]}`)
	}))
	defer other.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("stored key missing")
		}
		var payload struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&payload)
		switch payload.Model {
		case "redirect":
			http.Redirect(w, r, other.URL, 307)
		case "bad":
			w.WriteHeader(401)
			fmt.Fprint(w, "private-fixture-body")
		case "truncated":
			fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"OK"}}]}`)
		case "user-echo":
			fmt.Fprint(w, `{"choices":[{"message":{"role":"user","content":"OK"}}]}`)
		case "too-large":
			fmt.Fprint(w, strings.Repeat(" ", 256<<10)+`{"choices":[{"message":{"content":"OK"}}]}`)
		default:
			fmt.Fprint(w, `{"error":"private-fixture-body","choices":[{"message":{"content":"OK"}}]}`)
		}
	}))
	defer upstream.Close()
	draft := map[string]any{"id": "gateway", "api": "openai-completions", "baseUrl": upstream.URL, "apiKey": key}
	if post("/api/providers", draft).Code != 200 {
		t.Fatal("save failed")
	}
	draft["apiKey"] = ""
	draft["model"] = "bad"
	if post(check, draft).Code != 400 {
		t.Fatal("missing confirmation accepted")
	}
	draft["confirmed"] = true
	draft["prompt"] = "custom"
	if post(check, draft).Code != 400 || calls.Load() != 0 {
		t.Fatal("custom request accepted")
	}
	delete(draft, "prompt")
	for model, want := range map[string]string{"bad": `"httpStatus":401`, "redirect": `"httpStatus":307`, "unexpected": "unconfirmed", "too-large": "unconfirmed", "truncated": "unconfirmed", "user-echo": "unconfirmed"} {
		draft["model"] = model
		w := post(check, draft)
		if !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), `"ok":false`) {
			t.Fatal(model, w.Body.String())
		}
	}
	if calls.Load() != 6 || forwarded.Load() != 0 {
		t.Fatal("retried or followed redirect")
	}
	draft["baseUrl"] = other.URL
	if !strings.Contains(post(check, draft).Body.String(), "unconfirmed") || forwarded.Load() != 1 {
		t.Fatal("non-OK reply accepted")
	}
	draft["api"] = "google-generative-ai"
	draft["model"] = "../other"
	if !strings.Contains(post(check, draft).Body.String(), "invalid") || forwarded.Load() != 1 {
		t.Fatal("unsafe model path accepted")
	}
}

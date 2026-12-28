package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

func TestWebFetchPublicURLs(t *testing.T) {
	for _, raw := range []string{"", "file:///tmp/a", "http://localhost/", "http://server/", "http://internal.local/", "http://metadata.google.internal/", "https://user:pass@go.dev/", "https://go.dev:8000/", "http://127.0.0.1/", "http://[::1]/", "http://[::ffff:127.0.0.1]/", "http://10.0.0.1", "http://0x7f.0.0.1", "http://2130706433/", "http://go.dev/%0d", "https://go.dev/?%74oken=secret", "https://go.dev/?X-Amz-Signature=secret", "https://go.dev/?api_key=secret", "https://go.dev/" + strings.Repeat("a", 2048)} {
		if publicFetchURL(raw) != nil {
			t.Errorf("accepted invalid URL: %.50s", raw)
		}
	}
	if u := publicFetchURL("https://go.dev/doc/?lang=zh#intro"); u == nil || u.String() != "https://go.dev/doc/?lang=zh" {
		t.Fatal(u)
	}
}

func fetchServer(t *testing.T) (*Server, permissions.Run) {
	t.Helper()
	b := permissions.New(time.Second, nil)
	s := &Server{services: Services{DataDir: t.TempDir(), Permissions: b}, webSearchHTTP: newWebSearchHTTP()}
	run := permissions.Run{RunID: "fetch", ProjectID: "p", Root: t.TempDir(), AutoApprove: true}
	_, done := b.Register(t.Context(), run)
	t.Cleanup(done)
	return s, run
}

func TestWebFetchContentAndIsolation(t *testing.T) {
	s, run := fetchServer(t)
	cfg := webSearchConfig{Provider: searchKeenable, KeenableKey: "fixture-page-key", APIKey: "fixture-other-key"}
	if err := saveWebSearchConfig(s.webSearchConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	s.keenable.ready = true
	calls := 0
	s.webSearchHTTP.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != keenableSearchURL || r.Header.Get("X-API-Key") != cfg.KeenableKey || r.Header.Get("X-Subscription-Token") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("incorrect provider or credentials")
		}
		var msg struct {
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Method != "tools/call" || msg.Params.Name != "fetch_page_content" {
			t.Fatal("wrong MCP method")
		}
		args := msg.Params.Arguments
		urls, _ := args["urls"].([]any)
		if len(args) != 4 || len(urls) != 1 || urls[0] != "https://go.dev/doc/" || args["max_chars"] != float64(3) || args["max_age_hours"] != float64(0) || args["output_format"] != "json" {
			t.Fatal(args)
		}
		return searchFixtureResponse(200, keenableFixturePage(`{"status":"ok","url":"https://go.dev/doc/","title":"Go","content":"中文🙂ABC","total_chars":6,"published_at":"2026-01-01","session_id":"PRIVATE","description":"PRIVATE"}`)), nil
	})
	invoke := func(args string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.serveWebFetch(t.Context(), w, run, []byte(args))
		return w
	}
	for _, raw := range []string{`{"url":"https://go.dev/","max_age_hours":721}`, `{"url":"https://go.dev/","max_age_hours":-2}`, `{"url":"https://go.dev/","max_chars":0}`, `{"url":"https://go.dev/","max_chars":20001}`, `{"url":"http://localhost"}`} {
		if w := invoke(raw); w.Code != 400 || calls != 0 {
			t.Fatalf("invalid request reached provider: %d", w.Code)
		}
	}
	w := invoke(`{"url":"https://go.dev/doc/#PRIVATE","max_chars":3,"max_age_hours":0}`)
	var page struct {
		fetchedPage
		Provider, Format string
		Untrusted        bool
	}
	if w.Code != 200 || calls != 1 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Provider != "Keenable" || page.Format != "markdown" || !page.Untrusted || !page.Truncated || page.Content != "中文🙂" || page.TotalChars != 6 || page.PublishedAt != "2026-01-01" || strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), "fixture-") {
		t.Fatal("invalid page, truncation or private data in result")
	}
	cfg.Provider = searchBrave
	if err := saveWebSearchConfig(s.webSearchConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	if w := invoke(`{"url":"https://go.dev/doc/"}`); w.Code != 409 || calls != 1 {
		t.Fatal("Brave selection must not send URLs to another provider")
	}
}

func TestWebFetchFailurePrivacy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"blocked", 200, `{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"Error fetching PRIVATE: denied (target_blocked) Fix: PRIVATE"},{"type":"text","text":"session_id: PRIVATE"}]}}`, "do not retry or bypass"},
		{"empty", 200, keenableFixturePage(`{"url":"https://go.dev/doc/","status":"ok","content":"","title":"PRIVATE"}`), "no readable content"},
		{"unsafe source", 200, keenableFixturePage(`{"url":"http://localhost/","status":"ok","content":"PRIVATE"}`), "invalid response"},
		{"invalid", 200, "PRIVATE", "invalid response"},
		{"throttled", 429, "PRIVATE", "rate limiting"},
		{"key", 401, "PRIVATE", "API key"},
		{"redirect", 302, "PRIVATE", "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, run := fetchServer(t)
			s.keenable.ready = true
			calls := 0
			s.webSearchHTTP.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("X-API-Key") != "" {
					t.Fatal("unexpected credentials")
				}
				return searchFixtureResponse(tc.status, tc.body), nil
			})
			w := httptest.NewRecorder()
			s.serveWebFetch(t.Context(), w, run, []byte(`{"url":"https://go.dev/doc/PRIVATE"}`))
			if calls != 1 || w.Code != 502 || strings.Contains(w.Body.String(), "PRIVATE") || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatal(calls, w.Code, w.Body.String())
			}
		})
	}
}

func TestWebFetchLive(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_KEENABLE") != "1" {
		t.Skip("opt-in public network check")
	}
	s, run := fetchServer(t)
	w := httptest.NewRecorder()
	s.serveWebFetch(t.Context(), w, run, []byte(`{"url":"https://go.dev/doc/","max_chars":1200}`))
	var page fetchedPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || !strings.Contains(page.Content, "Go") || !page.Truncated || utf8.RuneCountInString(page.Content) > 1200 {
		t.Fatalf("status=%d truncated=%v length=%d", w.Code, page.Truncated, len(page.Content))
	}
	t.Logf("source=%s title=%s chars=%d total=%d truncated=%v", page.URL, page.Title, utf8.RuneCountInString(page.Content), page.TotalChars, page.Truncated)
}

func TestWebFetchBatchPromptAndAlignment(t *testing.T) {
	s, run := fetchServer(t)
	cfg := webSearchConfig{Provider: searchKeenable}
	if err := saveWebSearchConfig(s.webSearchConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	s.keenable.ready = true
	calls := 0
	s.webSearchHTTP.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var msg struct {
			Params struct {
				Arguments map[string]any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Params.Arguments["prompt"] != "extract limits" {
			t.Fatalf("missing prompt: %+v", msg.Params.Arguments)
		}
		// Return out-of-order results including one item failure and one mismatched host.
		body := keenableFixturePage(`{"results":[
			{"status":"error","url":"https://docs.example.org/b","error":"target_blocked: PRIVATE"},
			{"status":"ok","url":"https://docs.example.org/a","title":"Page A","content":"Rate limit is 10 rps","total_chars":20},
			{"status":"ok","url":"https://evil.other.org/c","title":"Swapped","content":"WRONG"}
		]}`)
		return searchFixtureResponse(200, body), nil
	})

	invoke := func(raw string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.serveWebFetch(t.Context(), w, run, []byte(raw))
		return w
	}

	// Reject duplicate URLs, private URL in batch, secret in prompt, and >10 free URLs before hitting provider.
	if w := invoke(`{"urls":["https://go.dev/a","https://go.dev/a"]}`); w.Code != 400 || calls != 0 {
		t.Fatalf("expected duplicate rejection: %d %d", w.Code, calls)
	}
	if w := invoke(`{"urls":["https://go.dev/a","http://127.0.0.1/b"]}`); w.Code != 400 || calls != 0 {
		t.Fatalf("expected private URL rejection: %d %d", w.Code, calls)
	}
	if w := invoke(`{"urls":["https://go.dev/a"],"prompt":"use token sk-1234567890abcdef1234567890abcdef"}`); w.Code != 400 || calls != 0 {
		t.Fatalf("expected secret prompt rejection: %d %d", w.Code, calls)
	}
	var eleven []string
	for i := range 11 {
		eleven = append(eleven, `"https://go.dev/p`+string(rune('a'+i))+`"`)
	}
	if w := invoke(`{"urls":[` + strings.Join(eleven, ",") + `]}`); w.Code != 400 || calls != 0 {
		t.Fatalf("expected free >10 URL rejection: %d %d", w.Code, calls)
	}

	// Valid batch with prompt: preserves requested index order, marks format=provider_extraction, isolates per-item errors and prevents cross-host swaps.
	w := invoke(`{"urls":["https://docs.example.org/a","https://docs.example.org/b","https://docs.example.org/c"],"prompt":"extract limits"}`)
	if w.Code != 200 || calls != 1 {
		t.Fatalf("batch fetch failed: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), "WRONG") {
		t.Fatalf("leaked private or swapped payload: %s", w.Body.String())
	}
	var resp struct {
		Provider  string            `json:"provider"`
		Untrusted bool              `json:"untrusted"`
		Items     []fetchedPageItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Provider != "Keenable" || !resp.Untrusted || len(resp.Items) != 3 {
		t.Fatalf("unexpected envelope: %+v", resp)
	}
	if resp.Items[0].Status != "ok" || resp.Items[0].Format != "provider_extraction" || resp.Items[0].Content != "Rate limit is 10 rps" {
		t.Fatalf("unexpected item 0: %+v", resp.Items[0])
	}
	if resp.Items[1].Status != "error" || resp.Items[1].ErrorCode != "target_blocked" {
		t.Fatalf("unexpected item 1: %+v", resp.Items[1])
	}
	if resp.Items[2].Status != "error" || resp.Items[2].ErrorCode != "invalid_response" {
		t.Fatalf("unexpected item 2 (must reject cross-host swap): %+v", resp.Items[2])
	}
}

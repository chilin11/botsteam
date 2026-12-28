package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/permissions"
)

type searchFixtureTransport func(*http.Request) (*http.Response, error)

func (f searchFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func searchFixtureResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func keenableFixturePage(page string) string {
	text, _ := json.Marshal(page)
	return `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":` + string(text) + `}]}}`
}

func TestKeenableSearchTransport(t *testing.T) {
	const query = "Go API & 中文"
	const page = `{"results":[{"title":"Go docs","url":"https://go.dev/doc/","snippet":" intro "},{"title":"Duplicate","url":"https://go.dev/doc/"},{"title":"Unsafe","url":"javascript:alert(1)"},{"title":"User","url":"https://user@example.org/"},{"title":"Packages","url":"https://pkg.go.dev/"}]}`
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
		count      int
	}{
		{"results", keenableFixturePage(page), 200, nil, 2},
		{"empty", keenableFixturePage(`{"results":[]}`), 200, nil, 0},
		{"invalid", keenableFixturePage(`{}`), 200, errKeenableFormat, 0},
		{"tool rejection", `{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"rate_limited: PRIVATE"}]}}`, 200, errKeenableLimit, 0},
		{"invalid id", `{"jsonrpc":"2.0","id":1,"result":{}}`, 200, errKeenableFormat, 0},
		{"oversized", strings.Repeat("x", (512<<10)+1), 200, errKeenableFormat, 0},
		{"redirect", "", 302, errKeenableFailed, 0},
		{"rejected key", "", 401, errKeenableKey, 0},
		{"forbidden", "", 403, errKeenableKey, 0},
		{"rate limited", "", 429, errKeenableLimit, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newWebSearchHTTP()
			calls := 0
			client.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "POST" || r.URL.String() != keenableSearchURL || r.Header.Get("MCP-Protocol-Version") != keenableProtocol || r.Header.Get("X-API-Key") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Fatal("wrong Keenable request")
				}
				var m struct {
					Method string
					Params struct {
						Name      string
						Arguments struct {
							Query  string
							Limit  int    `json:"max_results"`
							Format string `json:"output_format"`
						}
					}
				}
				if json.NewDecoder(r.Body).Decode(&m) != nil || m.Method != "tools/call" || m.Params.Name != "search_web_pages" || m.Params.Arguments.Query != query || m.Params.Arguments.Limit != 5 || m.Params.Arguments.Format != "json" {
					t.Fatal("bad search request")
				}
				return searchFixtureResponse(tc.status, tc.body), nil
			})
			s := &Server{}
			s.keenable.ready = true
			got, err := s.keenableSearch(t.Context(), client, webSearchConfig{}, query, 5)
			if calls != 1 || err != tc.want || len(got) != tc.count || (tc.want == nil && got == nil) {
				t.Fatalf("calls=%d results=%v err=%v", calls, got, err)
			}
			if tc.count > 0 && (got[0].Snippet != "intro" || got[1].Title != "Packages") {
				t.Fatal(got)
			}
		})
	}
}

func TestKeenableLive(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_KEENABLE") != "1" {
		t.Skip("opt-in public network check")
	}
	s := &Server{}
	for _, q := range []string{"Go programming language documentation", "Go standard library documentation"} {
		rows, err := s.keenableSearch(t.Context(), newWebSearchHTTP(), webSearchConfig{Provider: searchKeenable}, q, 2)
		if err != nil || len(rows) == 0 || len(rows) > 2 {
			t.Fatalf("results=%d err=%v", len(rows), err)
		}
	}
}

func TestWebSearchOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		status         int
		body           string
		err            error
		want           string
	}{
		{"protocol", searchKeenable, 200, "PRIVATE", nil, "invalid search response"},
		{"limited", searchKeenable, 429, "", nil, "rate limiting"},
		{"empty", searchKeenable, 200, keenableFixturePage(`{"results":[]}`), nil, `"status":"no_results"`},
		{"timeout", searchKeenable, 0, "", context.DeadlineExceeded, "timed out"},
		{"network", searchKeenable, 0, "", errors.New("PRIVATE"), "network transport"},
		{"brave key", searchBrave, 401, "PRIVATE", nil, "rejected the API key"},
		{"brave limited", searchBrave, 429, "PRIVATE", nil, "rate limiting"},
		{"brave timeout", searchBrave, 0, "", context.DeadlineExceeded, "timed out"},
		{"brave network", searchBrave, 0, "", errors.New("PRIVATE"), "network transport"},
		{"missing key", searchBrave, -1, "", nil, "key is missing"},
		{"unknown provider", "other", -1, "", nil, "not configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := permissions.New(time.Second, nil)
			s := &Server{services: Services{Permissions: b, DataDir: t.TempDir()}, webSearchHTTP: newWebSearchHTTP()}
			s.keenable.ready = true
			cfg := webSearchConfig{Provider: tc.provider}
			if tc.provider == searchBrave && tc.status >= 0 {
				cfg.APIKey = "PRIVATE"
			}
			if err := saveWebSearchConfig(s.webSearchConfigPath(), cfg); err != nil {
				t.Fatal(err)
			}
			run := permissions.Run{RunID: "r", ProjectID: "p", Root: t.TempDir(), AutoApprove: true}
			_, cleanup := b.Register(t.Context(), run)
			defer cleanup()
			calls := 0
			s.webSearchHTTP.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc.err != nil {
					return nil, tc.err
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			w := httptest.NewRecorder()
			s.serveWebSearch(t.Context(), w, run, []byte(`{"query":"PRIVATE"}`))
			body := w.Body.String()
			wantCalls, wantStatus := 1, 502
			if tc.status < 0 {
				wantCalls, wantStatus = 0, 500
			} else if tc.name == "empty" {
				wantStatus = 200
			}
			if calls != wantCalls || w.Code != wantStatus || !strings.Contains(body, tc.want) || strings.Contains(body, "PRIVATE") {
				t.Fatalf("calls=%d status=%d body=%s", calls, w.Code, body)
			}
			if tc.name == "limited" && (!strings.Contains(body, "Keenable") || !strings.Contains(body, "Settings") || !strings.Contains(body, "do not retry")) {
				t.Fatal(body)
			}
		})
	}
}

func TestKeenableConcurrentStatelessInitAndRevisionChange(t *testing.T) {
	var initCalls, readyCalls, searches atomic.Int32
	client := newWebSearchHTTP()
	client.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
		var m struct{ Method string }
		if json.NewDecoder(r.Body).Decode(&m) != nil {
			return nil, errors.New("malformed request")
		}
		switch m.Method {
		case "initialize":
			initCalls.Add(1)
			return searchFixtureResponse(200, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`), nil
		case "notifications/initialized":
			readyCalls.Add(1)
			return searchFixtureResponse(202, ""), nil
		case "tools/call":
			searches.Add(1)
			return searchFixtureResponse(200, keenableFixturePage(`{"results":[]}`)), nil
		}
		return nil, errors.New("unexpected request")
	})
	s := &Server{}
	for revision := range 2 {
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				if _, err := s.keenableSearch(t.Context(), client, webSearchConfig{Provider: searchKeenable, Revision: revision}, "public query", 1); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
	}
	if initCalls.Load() != 2 || readyCalls.Load() != 2 || searches.Load() != 16 {
		t.Fatalf("handshakes %d notifications %d searches %d", initCalls.Load(), readyCalls.Load(), searches.Load())
	}
}

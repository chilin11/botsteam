package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

const duckResultsFixture = `<!doctype html>
<div class="result result--ad"><a class="result__a" href="https://example.org/ad">Ad</a></div>
<div class="result results_links"><h2><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F&amp;rut=test">Go &amp; <b>docs</b></a></h2>
<a class="result__snippet">Read the <b>official</b> documentation.</a></div>
<div class="result"><a class="result__a" href="https://go.dev/doc/">Duplicate</a></div>
<div class="result"><a class="result__a" href="javascript:alert(1)">Invalid scheme</a></div>
<div class="result"><a class="result__a" href="https://user@example.org/">User info</a></div>
<div class="result"><a class="result__a" href="https://pkg.go.dev/">Packages</a></div>`

func TestParseDuckResults(t *testing.T) {
	got, err := parseDuckResults([]byte(duckResultsFixture), 5)
	want := webSearchResult{Title: "Go & docs", URL: "https://go.dev/doc/", Snippet: "Read the official documentation."}
	if err != nil || len(got) != 2 || got[0] != want || got[1].URL != "https://pkg.go.dev/" {
		t.Fatalf("got %#v, %v", got, err)
	}
	got, err = parseDuckResults([]byte(duckResultsFixture), 1)
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("limit: %#v, %v", got, err)
	}
}

type duckFixtureTransport func(*http.Request) (*http.Response, error)

func (f duckFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDuckSearchTransport(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
		count      int
	}{
		{"results", duckResultsFixture, 200, nil, 2},
		{"empty", `<div class="result--no-result">No results</div>`, 200, nil, 0},
		{"challenge", `<form id="anomaly-modal__challenge"></form>`, 200, errSearchBlocked, 0},
		{"blocked", "", 202, errSearchBlocked, 0},
		{"forbidden", "", 403, errSearchBlocked, 0},
		{"rate limited", "", 429, errSearchLimited, 0},
		{"changed markup", `<p>Unexpected page</p>`, 200, errSearchFormat, 0},
		{"oversized", strings.Repeat("x", maxSearchHTML+1), 200, errSearchFailed, 0},
		{"redirect", "", 302, errSearchFailed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const query = "Go API & 中文"
			calls := 0
			client := newWebSearchHTTP()
			client.Transport = duckFixtureTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				// DuckDuckGo's bot check rejects GET and non-browser agents, so the query
				// travels only in the form body of a POST, never in the URL.
				if r.ParseForm() != nil || r.Method != http.MethodPost || r.URL.Scheme != "https" || r.URL.Host != "html.duckduckgo.com" || r.URL.Path != "/html/" || r.URL.RawQuery != "" || r.PostForm.Get("q") != query || len(r.PostForm) != 1 || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.Header.Get("User-Agent") != duckSearchUA || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected provider request: %v", r)
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://example.org/other"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			got, err := duckSearch(t.Context(), client, query, 5)
			if calls != 1 || err != tc.want || len(got) != tc.count || (tc.want == nil && got == nil) {
				t.Fatalf("calls=%d got=%#v err=%v; want %d results, %v", calls, got, err, tc.count, tc.want)
			}
		})
	}
}

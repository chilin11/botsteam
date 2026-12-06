package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestWebSearchSettingsSwitchAndLocalRuntime(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewServer(db, nil, nil, dir)
	broker := permissions.New(time.Second, nil)
	s.ConfigureServices(Services{Permissions: broker, DataDir: dir})
	const key = "brave-fixture-write-only"
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:54321"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("API leaked the search key")
		}
		return w
	}
	const settings = "/api/web-search/settings"
	check := func(method, body string, status int, contains string) {
		t.Helper()
		w := request(method, settings, body, s.security.token)
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Fatalf("%s got %d %s, want %d containing %q", method, w.Code, w.Body.String(), status, contains)
		}
	}
	check("GET", "", 200, `"provider":"duckduckgo"`)
	check("POST", `{"provider":"unsupported","revision":0}`, 400, "unknown")
	check("POST", `{"provider":"brave","revision":0}`, 400, "key is required")
	check("POST", `{"provider":"brave","revision":0,"api_key":"`+key+`"}`, 200, `"has_api_key":true`)
	check("GET", "", 200, `"revision":1`)
	check("POST", `{"provider":"duckduckgo","revision":0}`, 409, "reload")
	info, err := os.Stat(s.webSearchConfigPath())
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("credential file is not private: %v (%v)", info, err)
	}

	const query = "Go documentation"
	var providers []string
	s.webSearchHTTP = newWebSearchHTTP()
	s.webSearchHTTP.Transport = duckFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("q") != query || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected query or leaked run credentials")
		}
		providers = append(providers, r.URL.Host)
		body := duckResultsFixture
		switch r.URL.Host {
		case "api.search.brave.com":
			if r.Header.Get("X-Subscription-Token") != key || r.URL.Query().Get("count") != "1" {
				t.Fatal("missing Brave credentials or result bound")
			}
			body = `{"type":"search","web":{"results":[{"title":"Go docs","url":"https://go.dev/doc/","description":"Official docs"},{"title":"Test extra result","url":"https://go.dev/extra"}]}}`
		case "html.duckduckgo.com":
			if r.Header.Get("X-Subscription-Token") != "" {
				t.Fatal("Brave key sent to DuckDuckGo")
			}
		default:
			t.Fatal("unexpected search destination")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	run := permissions.Run{RunID: "web-search-local", ProjectID: "proj_botsteam", TaskID: "search-test", EmployeeID: "bot_frontend", Root: dir, ToolCapabilities: []string{}}
	if err := broker.SetPolicy(permissions.Policy{ProjectID: run.ProjectID, Root: run.Root, Capabilities: []string{"network"}}); err != nil {
		t.Fatal(err)
	}
	token, closeRun := broker.Register(t.Context(), run)
	defer closeRun()
	for i, provider := range []string{"Brave Search", "DuckDuckGo"} {
		if i == 1 {
			check("POST", `{"provider":"duckduckgo","revision":1}`, 200, `"has_api_key":false`)
			raw, err := os.ReadFile(s.webSearchConfigPath())
			if err != nil || strings.Contains(string(raw), key) {
				t.Fatalf("switch retained former provider key: %v", err)
			}
		}
		w := request(http.MethodPost, "/api/runtime/tool", `{"name":"web_search","args":{"query":"`+query+`","limit":1}}`, token)
		if text := w.Body.String(); w.Code != 200 || !strings.Contains(text, `"provider":"`+provider+`"`) || !strings.Contains(text, "https://go.dev/doc/") || strings.Contains(text, "go.dev/extra") {
			t.Fatalf("unexpected %s tool result: %d %s", provider, w.Code, text)
		}
	}
	if strings.Join(providers, ",") != "api.search.brave.com,html.duckduckgo.com" {
		t.Fatal(providers)
	}
}

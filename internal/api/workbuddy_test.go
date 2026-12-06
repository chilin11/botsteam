package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/piruntime"
)

type workBuddyFixture func(*http.Request) (*http.Response, error)

func (f workBuddyFixture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Real bundled Pi and app routes, fake upstream only. Explicitly fail closed
// on unexpected HTTP; never consult a user's live WorkBuddy/Pi credentials.
func TestWorkBuddyOAuthToBundledPi(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("no bundled Pi")
	}
	t.Setenv("HOME", t.TempDir())
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: root})
	agent := filepath.Join(root, "agent")
	var mu sync.Mutex
	login := 0
	var chats []string
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	http.DefaultTransport = workBuddyFixture(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Scheme != "https" || r.URL.Host != "www.workbuddy.ai" {
			return nil, fmt.Errorf("unexpected fixture destination")
		}
		body, ct := "", "application/json"
		switch r.URL.Path {
		case "/v2/plugin/auth/state":
			login++
			body = fmt.Sprintf(`{"code":0,"data":{"state":"s%d","authUrl":"https://www.workbuddy.ai/login?platform=CLI&state=s%d"}}`, login, login)
		case "/v2/plugin/auth/token":
			if r.URL.Query().Get("state") != fmt.Sprintf("s%d", login) {
				t.Error("wrong login state")
			}
			body = fmt.Sprintf(`{"code":0,"data":{"accessToken":"fixture-access-%d","refreshToken":"fixture-refresh-%d","expiresIn":7200,"nickname":"Account %d"}}`, login, login, login)
		case "/v3/config":
			body = `{"code":0,"data":{"agents":[{"name":"cli","models":["fixture"]}],"models":[{"id":"fixture","name":"Fixture","credits":"x0.00","maxInputTokens":32000,"maxOutputTokens":2048}]}}`
		case "/v2/chat/completions":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			var msg struct {
				Model    string
				Stream   bool
				Messages []struct {
					Role    string
					Content any
				}
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Model != "fixture" || !msg.Stream || len(msg.Messages) < 2 || msg.Messages[0].Role != "system" || !strings.Contains(string(raw), "fixture-user-message") {
				t.Error("Pi wire model/messages differ")
			}
			if strings.Contains(string(raw), "fixture-access") || r.Header.Get("X-Refresh-Token") != "" {
				t.Error("credential leak on model wire")
			}
			chats = append(chats, r.Header.Get("Authorization"))
			ct = "text/event-stream"
			body = "data: {\"id\":\"f\",\"object\":\"chat.completion.chunk\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"fixture-ok\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"f\",\"object\":\"chat.completion.chunk\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		default:
			return nil, fmt.Errorf("unexpected fixture path")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	call := func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, path, strings.NewReader(body)))
		if w.Code != want || strings.Contains(w.Body.String(), "fixture-access") || strings.Contains(w.Body.String(), "fixture-refresh") {
			t.Fatalf("%s: status %d, unexpected response: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	prefix := "/api/workbuddy/global"
	for range 2 {
		call("POST", prefix+"/login", "{}", 200)
		if !strings.Contains(call("POST", prefix+"/poll", "{}", 200), `"done":true`) {
			t.Fatal("login did not complete")
		}
		call("POST", prefix+"/catalog", "{}", 200)
	}
	call("POST", "/api/providers", `{"id":"workbuddy-ai"}`, 409)
	call("POST", prefix+"/models", `{"models":[{"id":"unknown"}]}`, 400)
	call("POST", prefix+"/models", `{"models":[{"id":"fixture","baseUrl":"https://not-trusted.invalid","headers":{"x-test":"never"}}]}`, 200)
	call("POST", prefix+"/rotation", `{"enabled":true}`, 200)
	if !strings.Contains(call("GET", "/api/models", "", 200), `"provider":"workbuddy-ai"`) || strings.Contains(call("GET", "/api/workbuddy/cn", "", 200), "Account 1") {
		t.Fatal("model list or region isolation")
	}
	for range 2 {
		func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c, e := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: agent, WorkDir: t.TempDir(), ProviderID: "workbuddy-ai", ModelID: "fixture", RotateWorkBuddy: true})
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			if e = c.Start(ctx); e != nil {
				t.Fatal(e)
			}
			if _, e = c.ConfirmStartup(ctx); e != nil {
				t.Fatal(e)
			}
			if _, e = c.Prompt(ctx, "fixture-user-message"); e != nil {
				t.Fatal(e)
			}
			if e = c.WaitSettled(ctx); e != nil {
				t.Fatal(e)
			}
			if text, e := c.FinalResult(ctx); e != nil || text != "fixture-ok" {
				t.Fatal(text, e)
			}
		}()
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(chats, ",") != "Bearer fixture-access-2,Bearer fixture-access-1" {
		t.Fatalf("expected two round-robin fixture accounts, got %v", chats)
	}
}

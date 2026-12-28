package api_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/permissions"
)

func TestDisabledRoleToolsAreRejectedBeforeApprovalOrExecution(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker})
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "role-run", TaskID: "role-task", ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Root: t.TempDir(), ToolCapabilities: []string{}})
	defer cleanup()
	for _, tc := range []struct{ path, body string }{
		{"authorize", `{"call_id":"read","tool":"read","input":{"path":"fixture.txt"}}`},
		{"authorize", `{"call_id":"write","tool":"write","input":{"path":"fixture.txt","content":"must not write"}}`},
		{"authorize", `{"call_id":"shell","tool":"bash","input":{"command":"must not run"}}`},
		{"browser", `{"action":"navigate","url":"http://127.0.0.1:9999/"}`},
		{"tool", `{"name":"BrowserPreview","args":{"path":"fixture.html"}}`},
		{"tool", `{"name":"preview_file","args":{"path":"fixture.html"}}`},
		{"tool", `{"name":"computer_screenshot","args":{}}`},
		{"tool", `{"name":"computer_action","args":{"action":"click","x":1,"y":1}}`},
		{"tool", `{"name":"delegate_tasks","args":{}}`},
		{"tool", `{"name":"team_list","args":{}}`},
	} {
		t.Run(tc.body, func(t *testing.T) {
			r := request("POST", "/api/runtime/"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != 403 || !strings.Contains(w.Body.String(), "disabled") {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
	if len(broker.List("")) != 0 {
		t.Fatal("disabled tools produced permission requests")
	}
}

func TestWebSearchRespectsNetworkApprovalInLocalAndSSHProjects(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	var broker *permissions.Broker
	var pending []permissions.Request
	broker = permissions.New(time.Second, func(p permissions.Request) {
		if p.Status == "pending" {
			pending = append(pending, p)
			if err := broker.Resolve(p.ID, false); err != nil {
				t.Error(err)
			}
		}
	})
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	for _, tc := range []struct {
		tool, root, args, message string
		status, requests          int
	}{
		{"web_search", t.TempDir(), `{"query":"Go documentation","limit":9}`, "limit of 1", 400, 0},
		{"web_search", t.TempDir(), `{"query":"Go documentation"}`, "permission denied", 403, 1},
		{"web_search", permissions.RemoteRootKey("fixture-host", "root"), `{"query":"Go documentation"}`, "permission denied", 403, 1},
		{"web_fetch", t.TempDir(), `{"url":"https://go.dev/doc/"}`, "permission denied", 403, 1},
		{"web_fetch", permissions.RemoteRootKey("fixture-host", "root"), `{"url":"https://go.dev/doc/"}`, "permission denied", 403, 1},
		{"web_fetch", t.TempDir(), `{"url":"http://127.0.0.1/private"}`, "public HTTP", 400, 0},
		{"web_fetch", t.TempDir(), `{"url":"https://go.dev/doc/","headers":{}}`, "unknown_field", 400, 0},
		{"web_fetch", t.TempDir(), `{"url":"https://go.dev/doc/","max_chars":null}`, "invalid_type", 400, 0},
	} {
		pending = nil
		token, cleanup := broker.Register(t.Context(), permissions.Run{RunID: "web-search", TaskID: "search-task", ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Root: tc.root, ToolCapabilities: []string{}})
		r := request("POST", "/api/runtime/tool", strings.NewReader(`{"name":"`+tc.tool+`","args":`+tc.args+`}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		cleanup()
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) || len(pending) != tc.requests {
			t.Fatalf("status=%d body=%s approvals=%v", w.Code, w.Body.String(), pending)
		}
		if len(pending) > 0 && (pending[0].Capability != "network" || pending[0].Resource != "https://api.keenable.ai/mcp") {
			t.Fatalf("unexpected approval: %+v", pending[0])
		}
	}
}

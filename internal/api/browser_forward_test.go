package api_test

import (
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrowserForwardOnlyForRemoteProjects(t *testing.T) {
	f := newBrowserFixture(t)
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("POST", "/api/browser/forward", strings.NewReader(`{"project_id":"proj_botsteam","employee_id":"bot_frontend","url":"http://localhost:3000"}`)))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "remote SSH") {
		t.Fatalf("local project forward = %d %s", w.Code, w.Body.String())
	}
}

// A remote project's localhost is the SSH host. Without a live forward the
// navigation fails closed and never reaches this machine's Browser host.
func TestRemoteProjectLoopbackNavigationFailsClosedWithoutForward(t *testing.T) {
	f := newBrowserFixture(t)
	ctx := context.Background()
	ws := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "authority-offline", CanonicalRoot: "/srv/app", RootIdentity: "dev:1:ino:2", OS: "linux", Arch: "arm64", PathFlavor: "posix"}
	p := &core.Project{ID: "remote-browser-project", Name: "Remote", Mode: core.ModeDirect, SettingsJSON: "{}", Workspace: ws}
	if err := f.db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "remote-browser-task", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Remote Browser check"}
	if err := f.db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	runRoot := permissions.RemoteRootKey(ws.AuthorityID, ws.RootIdentity)
	runCtx, stopRun := context.WithCancel(ctx)
	token, done := f.broker.Register(runCtx, permissions.Run{RunID: "remote-browser-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: task.AssignedEmployeeID, Root: runRoot})
	t.Cleanup(func() { stopRun(); done() })
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("POST", "/api/browser/forward", strings.NewReader(`{"project_id":"`+p.ID+`","employee_id":"bot_frontend","url":"http://localhost:3000"}`)))
	if w.Code != 503 {
		t.Fatalf("offline UI forward = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("POST", "/api/browser/forward", strings.NewReader(`{"project_id":"`+p.ID+`","employee_id":"bot_frontend","url":"https://example.com"}`)))
	if w.Code != 400 {
		t.Fatalf("non-loopback UI forward = %d %s", w.Code, w.Body.String())
	}

	if err := f.broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: runRoot, Capabilities: []string{"browser_control"}}); err != nil {
		t.Fatal(err)
	}
	pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	poll := make(chan *httptest.ResponseRecorder, 1)
	go func() { poll <- f.request(pollCtx, "GET", "/api/browser-host/poll", browserHostToken, "") }()
	for !f.host.Available() && pollCtx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	w = f.request(ctx, "POST", "/api/runtime/browser", token, `{"action":"navigate","url":"http://localhost:3000/"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "remote port forward unavailable") {
		t.Fatalf("remote loopback navigate = %d %s", w.Code, w.Body.String())
	}
	cancel()
	if got := <-poll; got.Code == 200 {
		t.Fatalf("Browser host received a command: %s", got.Body.String())
	}
}

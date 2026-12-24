package api_test

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

// Loops run every tool unasked, so a Bot in an ordinary chat needs that chat's
// terminal grant (or one approval) to schedule one; automatic work does not.
func TestLoopCreateNeedsTheChatTerminalGrant(t *testing.T) {
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	root := evalSymlinks(t, t.TempDir())
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	bot, _ := db.GetEmployee(ctx, "bot_frontend")
	bot.ProviderID, bot.ModelID = "fixture", "fixture"
	if err := db.UpsertEmployee(ctx, bot); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(100*time.Millisecond, nil)
	if err := broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json")); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker})
	call := func(id string, auto bool, caps ...string) (int, string) {
		task := &core.Task{ID: id, ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id, Persist: auto}
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		token, done := broker.Register(ctx, permissions.Run{RunID: id, TaskID: id, ProjectID: p.ID, EmployeeID: "bot_frontend", Root: root, AutoApprove: auto, ToolCapabilities: caps})
		defer done()
		req := httptest.NewRequest("POST", "/api/runtime/tool", strings.NewReader(`{"name":"loop_create","call_id":"c","args":{"task":"tick","every_minutes":60}}`))
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := call("ask", false); code != 403 {
		t.Fatal("ungranted chat scheduled a Loop:", code, body)
	}
	if jobs, err := db.ListLoopJobs(ctx, p.ID); err != nil || len(jobs) != 0 {
		t.Fatal(jobs, err)
	}
	if code, body := call("persist", true); code != 200 {
		t.Fatal(code, body)
	}
	if err := broker.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	if code, body := call("trusted", false); code != 200 {
		t.Fatal(code, body)
	}
	if err := broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"network"}}); err != nil {
		t.Fatal(err)
	}
	if code, body := call("no-shell", false, "files"); code != 403 {
		t.Fatal("network grant scheduled a Loop:", code, body)
	}
	requests := broker.List(p.ID)
	if len(requests) == 0 {
		t.Fatal("missing Loop approval request")
	}
	last := requests[len(requests)-1]
	if last.RunID != "no-shell" || last.CallID != "c" || last.AllowedScopes[0] != "once" || last.Status != "expired" {
		t.Fatalf("expected a one-time Loop approval, got %+v", last)
	}
	if code, body := call("persist-no-shell", true, "files"); code != 200 {
		t.Fatal(code, body)
	}
}

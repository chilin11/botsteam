package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/computeruse"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestComputerPermissionSettingsBoundary(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	const endpoint = "/api/computer-use/permissions"
	call := func(method, body string, auth bool) *httptest.ResponseRecorder {
		r := request(method, endpoint, strings.NewReader(body))
		if !auth {
			r.Header.Del("Authorization")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	srv.ConfigureServices(api.Services{Computer: computeruse.NewWithRunner(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("unsupported platform must never touch the desktop")
		return nil, nil
	}, "windows")})
	if w := call("POST", `{"kind":"screen"}`, false); w.Code != 401 {
		t.Fatalf("anonymous request=%d", w.Code)
	}
	if w := call("POST", `{"kind":"screen","action":"click"}`, true); w.Code != 400 {
		t.Fatalf("settings accepted unrelated input=%d", w.Code)
	}
	if w := call("POST", `{"kind":"other"}`, true); w.Code != 400 {
		t.Fatalf("unknown permission=%d", w.Code)
	}
	w := call("GET", "", true)
	var flags map[string]bool
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &flags) != nil || len(flags) != 3 {
		t.Fatalf("unsupported status=%d %s", w.Code, w.Body.String())
	}
	for _, k := range []string{"supported", "screen_recording", "accessibility"} {
		if v, ok := flags[k]; !ok || v {
			t.Fatalf("bad unsupported state %v", flags)
		}
	}
}

// Denial stops before even requesting macOS access; receiving consent does
// not re-run the interrupted operation (the Settings window may have focus).
func TestComputerUseFirstRequestDoesNotReplay(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = t.TempDir()
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "first-capture", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "observe"}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	b := permissions.New(30*time.Millisecond, nil)
	token, done := b.Register(ctx, permissions.Run{RunID: "fixture-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: task.AssignedEmployeeID, Root: p.RootPath})
	defer done()
	var ops []string
	srv.ConfigureServices(api.Services{Permissions: b, Computer: computeruse.NewWithRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		var in struct{ Op, Kind string }
		if err := json.Unmarshal([]byte(args[0]), &in); err != nil {
			return nil, err
		}
		ops = append(ops, in.Op+":"+in.Kind)
		if in.Op == "capture" {
			return []byte(`{"ok":false,"error":"screen"}`), nil
		}
		return []byte(`{"ok":true,"supported":true,"screen_recording":true,"accessibility":false}`), nil
	}, "darwin")})
	call := func() *httptest.ResponseRecorder {
		r := request("POST", "/api/runtime/tool", strings.NewReader(`{"name":"computer_screenshot","call_id":"shot","args":{}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	if w := call(); w.Code != 403 || len(ops) != 0 {
		t.Fatalf("unapproved: %d %v", w.Code, ops)
	}
	if err = b.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: p.RootPath, Capabilities: []string{"computer_observe"}}); err != nil {
		t.Fatal(err)
	}
	if w := call(); w.Code != 409 || !strings.Contains(w.Body.String(), "not performed") || strings.Join(ops, ",") != "capture:,request:screen" {
		t.Fatalf("consent: %d %s ops=%v", w.Code, w.Body.String(), ops)
	}
}

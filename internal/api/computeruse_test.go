package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/computeruse"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

// Fake desktop: records helper ops, never touches the real machine.
type fakeDesktop struct {
	mu  sync.Mutex
	ops []string
}

func (d *fakeDesktop) run(_ context.Context, name string, args ...string) ([]byte, error) {
	switch name {
	case "/usr/bin/osascript":
		var payload map[string]any
		_ = json.Unmarshal([]byte(args[len(args)-1]), &payload)
		d.mu.Lock()
		d.ops = append(d.ops, payload["op"].(string))
		d.mu.Unlock()
		if payload["op"] == "info" {
			return []byte(`{"width":2000,"height":1000,"scale":2,"screen_recording":true,"accessibility":true}`), nil
		}
		return []byte(`{"ok":true}`), nil
	case "/usr/bin/sips":
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1000, 500)), nil)
		return nil, os.WriteFile(args[len(args)-1], buf.Bytes(), 0o600)
	}
	return nil, nil
}

func (d *fakeDesktop) actions() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []string{}
	for _, op := range d.ops {
		if op != "info" {
			out = append(out, op)
		}
	}
	return out
}

func TestComputerUseRequiresApprovalAndReturnsScreenshotImage(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(context.Background(), p)
	broker := permissions.New(150*time.Millisecond, nil)
	broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json"))
	desktop := &fakeDesktop{}
	srv.ConfigureServices(api.Services{Permissions: broker, Computer: computeruse.NewWithRunner(desktop.run, "darwin")})
	task := &core.Task{ID: "cu-task", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Check the native window"}
	db.CreateTask(context.Background(), task)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token, done := broker.Register(ctx, permissions.Run{RunID: "cu-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: "bot_frontend", Root: root})
	defer done()
	tool := func(name, args string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/runtime/tool", strings.NewReader(`{"name":"`+name+`","call_id":"c","args":`+args+`}`))
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}

	// Without a grant the request waits for the user and expires: nothing reaches the desktop.
	if w := tool("computer_action", `{"action":"key","keys":"cmd+q"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "computer_control") {
		t.Fatalf("unapproved control = %d %s", w.Code, w.Body.String())
	}
	if w := tool("computer_screenshot", `{}`); w.Code != 403 || !strings.Contains(w.Body.String(), "computer_observe") {
		t.Fatalf("unapproved observation = %d %s", w.Code, w.Body.String())
	}
	if got := desktop.actions(); len(got) != 0 {
		t.Fatalf("desktop touched without approval: %v", got)
	}
	if w := tool("computer_action", `{"action":"open_app","app":"/bin/sh"}`); w.Code != 400 {
		t.Fatalf("invalid input must be rejected before asking: %d %s", w.Code, w.Body.String())
	}

	grant := httptest.NewRecorder()
	srv.ServeHTTP(grant, request("POST", "/api/permission-policy", strings.NewReader(`{"project_id":"proj_botsteam","capabilities":["computer_observe","computer_control"]}`)))
	if grant.Code != 200 {
		t.Fatal(grant.Code, grant.Body.String())
	}
	w := tool("computer_screenshot", `{}`)
	var shot map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &shot) != nil || shot["width"].(float64) != 1000 || shot["mime_type"] != "image/jpeg" || len(shot["image_base64"].(string)) < 100 {
		t.Fatalf("screenshot = %d %.200s", w.Code, w.Body.String())
	}
	if w = tool("computer_action", `{"action":"click","x":500,"y":250}`); w.Code != 200 || !strings.Contains(w.Body.String(), "verify") {
		t.Fatalf("approved click = %d %s", w.Code, w.Body.String())
	}
	if got := desktop.actions(); len(got) != 1 || got[0] != "click" {
		t.Fatalf("desktop ops = %v", got)
	}
}

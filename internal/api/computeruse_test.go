package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http/httptest"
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
	mu      sync.Mutex
	ops     []string
	guarded []bool // whether each input carried the live-user guard
	pid     int
}

func (d *fakeDesktop) run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name != "BotsTeam-computer-use" || len(args) != 1 {
		return nil, fmt.Errorf("unexpected desktop transport %q", name)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(args[0]), &payload); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if payload["op"] == "capture" {
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1000, 500)), nil)
		return json.Marshal(map[string]any{"ok": true, "accessibility": true, "jpeg": buf.Bytes(), "geometry": map[string]int{"foreground_pid": d.pid, "display_id": 1, "width": 2000, "height": 1000, "pixel_width": 4000, "pixel_height": 2000}})
	}
	if g, _ := payload["geometry"].(map[string]any); g["foreground_pid"] != float64(d.pid) {
		return []byte(`{"error":"focus"}`), nil
	}
	d.ops = append(d.ops, payload["op"].(string))
	_, guarded := payload["user_idle_ms"]
	d.guarded = append(d.guarded, guarded)
	return []byte(`{"ok":true}`), nil
}

func (d *fakeDesktop) actions() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []string{}
	for _, op := range d.ops {
		if op != "capture" {
			out = append(out, op)
		}
	}
	return out
}

func TestComputerUseRequiresApprovalAndReturnsScreenshotImage(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := evalSymlinks(t, t.TempDir())
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(context.Background(), p)
	broker := permissions.New(150*time.Millisecond, nil)
	broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json"))
	desktop := &fakeDesktop{pid: 101}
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
	desktop.mu.Lock()
	desktop.pid++
	desktop.mu.Unlock()
	if w = tool("computer_action", `{"action":"key","keys":"return"}`); w.Code == 200 || !strings.Contains(w.Body.String(), "open_app") {
		t.Fatalf("changed foreground = %d %s", w.Code, w.Body.String())
	}

	if got := desktop.actions(); len(got) != 1 || got[0] != "click" {
		t.Fatalf("desktop ops = %v", got)
	}
	if len(desktop.guarded) != 1 || !desktop.guarded[0] {
		t.Fatal("input under a standing project grant must yield to live user input")
	}
}

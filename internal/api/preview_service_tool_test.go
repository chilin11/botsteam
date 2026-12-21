//go:build linux || darwin

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestPreviewServiceToolStartsOnlyWithOneTimeApproval(t *testing.T) {
	srv, b, root := newWiredAPI(t)
	t.Cleanup(func() { _ = StopPreviewServices(context.Background()) })
	task := &core.Task{ID: "task_preview_tool", ProjectID: "proj_botsteam", Mode: core.ModeDirect, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Title: "Preview tool"}
	if err := srv.store.CreateTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	// Even a standing project Shell grant must not start a service that outlives the Run.
	if err := b.SetPolicy(permissions.Policy{ProjectID: task.ProjectID, Root: root, Capabilities: []string{"shell"}}); err != nil {
		t.Fatal(err)
	}
	token, cleanup := b.Register(t.Context(), permissions.Run{RunID: "run_preview_tool", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: root})
	defer cleanup()
	tool := func(token, args string) *httptest.ResponseRecorder {
		return wiredRuntimeRequest(srv, token, "tool", `{"name":"preview_service","call_id":"preview-call","args":`+args+`}`)
	}
	reply := func(w *httptest.ResponseRecorder) map[string]any {
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if w := tool(token, `{"action":"status"}`); w.Code != 200 || reply(w)["running"] != false {
		t.Fatalf("idle status: %d %s", w.Code, w.Body.String())
	}
	marker := filepath.Join(root, "detached-preview")
	for _, args := range []string{`{"action":"start","command":"sleep 30","port":0}`, `{"action":"start","command":"touch ` + marker + ` &","port":8123}`, `{"action":"status","port":1}`, `{"action":"start","command":"x","port":1,"cwd":"/"}`, `{"action":"restart"}`} {
		if w := tool(token, args); w.Code != 400 {
			t.Fatalf("%s accepted: %d %s", args, w.Code, w.Body.String())
		}
	}
	if len(b.List(task.ProjectID)) != 0 {
		t.Fatal("invalid start reached approval")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	start := fmt.Sprintf(`{"action":"start","command":"echo ready-$PORT; exec sleep 30","port":%d}`, port)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- tool(token, start) }()
	var request permissions.Request
	for deadline := time.Now().Add(5 * time.Second); request.ID == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("start did not ask for approval despite the project Shell grant")
		}
		for _, pending := range b.List(task.ProjectID) {
			if pending.Status == "pending" {
				request = pending
			}
		}
	}
	if request.Capability != "shell" || request.AllowedScopes[0] != "once" || !strings.Contains(request.Resource, "exec sleep 30") || !strings.Contains(request.Reason, "keeps running after this task") {
		t.Fatalf("approval request %+v", request)
	}
	if err := b.ResolveScope(request.ID, true, "project"); err == nil {
		t.Fatal("one-time start approval was persisted for the project")
	}
	if err := b.Resolve(request.ID, true); err != nil {
		t.Fatal(err)
	}
	w := <-done
	if out := reply(w); w.Code != 200 || out["running"] != true || out["url"] != fmt.Sprintf("http://127.0.0.1:%d/", port) {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	var status map[string]any
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(fmt.Sprint(status["output"]), fmt.Sprintf("ready-%d", port)); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("service output/PORT missing: %v", status)
		}
		status = reply(tool(token, `{"action":"status"}`))
	}
	if w := tool(token, start); w.Code != 409 || !strings.Contains(w.Body.String(), "already running") {
		t.Fatalf("second start must report the running service: %d %s", w.Code, w.Body.String())
	}
	readOnly, done2 := b.Register(t.Context(), permissions.Run{RunID: "run_preview_read_only", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: root, ReadOnly: true})
	defer done2()
	if w := tool(readOnly, `{"action":"stop"}`); w.Code != 403 {
		t.Fatalf("read-only run reached preview_service: %d", w.Code)
	}
	w = tool(token, `{"action":"stop"}`)
	if out := reply(w); w.Code != 200 || out["running"] != false || out["stopped"] != true || out["cleanup"] != "confirmed" {
		t.Fatalf("stop: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("rejected detached start ran")
	}
}

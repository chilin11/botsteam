package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func wiredRuntimeRequest(srv *Server, token, endpoint, raw string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/runtime/"+endpoint, strings.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:50501"
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	return w
}

func canonicalWiredTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProductionRelinkMissingWorkspaceKeepsChatTools(t *testing.T) {
	srv, b, oldRoot := newWiredAPI(t)
	const project = "proj_botsteam"
	path := "/api/projects/" + project + "/path"
	newRoot := canonicalWiredTempDir(t)
	if w := relinkAPIRequest(srv, "PATCH", path, map[string]any{"path": newRoot, "expected_binding_revision": 0}, true); w.Code != 200 {
		t.Fatalf("relink: %d %s", w.Code, w.Body.String())
	}
	if err := os.Remove(newRoot); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "task_missing_relinked", ProjectID: project, Mode: core.ModeDirect, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Title: "Missing folder chat"}
	if err := srv.store.CreateTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	run := permissions.Run{RunID: "run_missing_relinked", TaskID: task.ID, ProjectID: project, EmployeeID: task.AssignedEmployeeID, Root: canonicalWiredTempDir(t), WorkspaceMissing: newRoot}
	token, done := b.Register(t.Context(), run)
	defer done()
	const chat = `{"name":"todo_write","call_id":"todo-missing","args":{"todos":[]}}`
	active, err := b.Lookup(token)
	if err != nil || active.BindingRevision != 1 || active.Root != run.Root {
		t.Fatalf("missing-workspace lookup (%+v): %v", active, err)
	}
	if w := wiredRuntimeRequest(srv, token, "tool", chat); w.Code != 200 {
		t.Fatalf("chat-only bridge: %d %s", w.Code, w.Body.String())
	}
	if w := wiredRuntimeRequest(srv, token, "file", `{"name":"read","call_id":"read-missing","args":{"path":"fixture.txt"}}`); w.Code != 403 {
		t.Fatalf("workspace file tool not fenced: %d", w.Code)
	}
	run.RunID, run.WorkspaceMissing = "wrong-binding", oldRoot
	rejected, cleanup := b.Register(t.Context(), run)
	defer cleanup()
	if w := wiredRuntimeRequest(srv, rejected, "tool", chat); w.Code != 401 {
		t.Fatalf("accepted missing-path alias for old binding: %d", w.Code)
	}
}

func TestProductionRelinkAfterCommandRecoveryRequiresAuditedAcknowledgement(t *testing.T) {
	srv, b, _ := newWiredAPI(t)
	ctx := t.Context()
	task := &core.Task{ID: "task_lost_supervisor", ProjectID: "proj_botsteam", Mode: core.ModeDirect, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Title: "Lost supervisor fixture"}
	if err := srv.store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	run := &core.Run{ID: "run_lost_supervisor", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
	if err := srv.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	job := store.CommandJob{ID: "cmd_lost_supervisor", TaskID: task.ID, RunID: run.ID, ToolCallID: "bash-call", Owner: store.CommandJobOwner{ProjectID: task.ProjectID, SessionKey: "fixture-thread", EmployeeID: task.AssignedEmployeeID}}
	if err := srv.store.ReserveCommandJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.RecoverCommandJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	unknown, err := srv.store.CommandJobForTask(ctx, task.ID, job.ID)
	if err != nil || unknown.State != "unknown" || unknown.Reason != "supervisor_lost" || unknown.ExitCode != nil {
		t.Fatalf("recovered command: %+v %v", unknown, err)
	}
	next := canonicalWiredTempDir(t)
	path := "/api/projects/" + task.ProjectID + "/path"
	target := map[string]any{"path": next, "expected_binding_revision": 0}
	if w := relinkAPIRequest(srv, "PATCH", path, target, true); w.Code != 409 || !strings.Contains(w.Body.String(), "project_busy") {
		t.Fatalf("unknown process did not block relink: %d %s", w.Code, w.Body.String())
	}
	discovery := "/api/projects/" + task.ProjectID + "/command-jobs/unconfirmed"
	if w := relinkAPIRequest(srv, "GET", discovery, nil, false); w.Code != 401 {
		t.Fatalf("unconfirmed jobs visible without workbench authentication: %d", w.Code)
	}
	w := relinkAPIRequest(srv, "GET", discovery, nil, true)
	var pending []store.CommandJobCleanupRef
	if err := json.Unmarshal(w.Body.Bytes(), &pending); err != nil || w.Code != 200 || len(pending) != 1 || pending[0].JobID != job.ID || pending[0].TaskID != task.ID || pending[0].Revision != unknown.Revision || pending[0].Reason != "supervisor_lost" {
		t.Fatalf("job lost before returning a receipt is not discoverable: %d %s", w.Code, w.Body.String())
	}
	ackPath := "/api/tasks/" + pending[0].TaskID + "/command-jobs/" + pending[0].JobID + "/acknowledge-cleanup"
	ack := map[string]any{"verified_externally": true, "expected_revision": pending[0].Revision}
	if w := relinkAPIRequest(srv, "POST", ackPath, ack, false); w.Code != 401 {
		t.Fatalf("ack route not authenticated: %d", w.Code)
	}
	token, cleanup := b.Register(ctx, permissions.Run{RunID: "different-live-run"})
	defer cleanup()
	req := httptest.NewRequest(http.MethodPost, "http://localhost"+ackPath, strings.NewReader(fmt.Sprintf(`{"verified_externally":true,"expected_revision":%d}`, unknown.Revision)))
	req.RemoteAddr = "127.0.0.1:50501"
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("Run token acknowledged cleanup: %d", w.Code)
	}
	if w := relinkAPIRequest(srv, "POST", ackPath, map[string]any{"verified_externally": false, "expected_revision": unknown.Revision}, true); w.Code != 400 {
		t.Fatalf("implicit consent accepted: %d", w.Code)
	}
	if w := relinkAPIRequest(srv, "POST", ackPath, map[string]any{"verified_externally": true, "expected_revision": unknown.Revision + 1}, true); w.Code != 409 {
		t.Fatalf("incorrect revision accepted: %d", w.Code)
	}
	w = relinkAPIRequest(srv, "POST", ackPath, ack, true)
	var result engine.CommandJobResult
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.State != "unknown" || result.Reason != "supervisor_lost" || result.ExitCode != nil || result.Revision != unknown.Revision+1 {
		t.Fatalf("unsafe acknowledgement: %d %s", w.Code, w.Body.String())
	}
	if w := relinkAPIRequest(srv, "POST", ackPath, ack, true); w.Code != 409 {
		t.Fatalf("duplicate acknowledgement: %d", w.Code)
	}
	if err = srv.store.RecoverCommandJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if w := relinkAPIRequest(srv, "GET", discovery, nil, true); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("acknowledged job still listed as unconfirmed: %d %s", w.Code, w.Body.String())
	}
	if w := relinkAPIRequest(srv, "PATCH", path, target, true); w.Code != 200 {
		t.Fatalf("acknowledged cleanup still blocked relink: %d %s", w.Code, w.Body.String())
	}
	rows, err := srv.store.ListEvents(ctx, task.ID, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range rows {
		if row.Type == "command_job_cleanup_acknowledged" {
			found++
			if row.RunID != run.ID || !strings.Contains(row.Payload, job.ID) || !strings.Contains(row.Payload, `"engine_verified":false`) {
				t.Fatalf("incorrect cleanup audit: %+v", row)
			}
		}
	}
	if found != 1 {
		t.Fatalf("expected exactly one cleanup audit, got %d", found)
	}
}

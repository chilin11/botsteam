//go:build darwin || linux

package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type restoreFixture struct {
	t                    *testing.T
	s                    *Server
	db                   *store.Store
	root, token, project string
}

func (f *restoreFixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = f.root
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatal(args, string(out), err)
	}
	return strings.TrimSpace(string(out))
}
func (f *restoreFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *restoreFixture) put(name, body string) {
	f.t.Helper()
	f.must(os.WriteFile(filepath.Join(f.root, name), []byte(body), 0644))
}
func (f *restoreFixture) read(name string) string {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, name))
	f.must(err)
	return string(raw)
}
func (f *restoreFixture) call(method, path, token string, csrf bool, body any, code int) map[string]any {
	f.t.Helper()
	data, err := json.Marshal(body)
	f.must(err)
	r := httptest.NewRequest(method, "http://localhost:8099"+path, bytes.NewReader(data))
	r.RemoteAddr = "127.0.0.1:1234"
	if csrf {
		r.Header.Set("X-Botsteam-CSRF", f.s.security.csrf)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	if w.Code != code {
		f.t.Fatalf("%s expected %d got %d %s", path, code, w.Code, w.Body.String())
	}
	var v map[string]any
	f.must(json.Unmarshal(w.Body.Bytes(), &v))
	return v
}
func (f *restoreFixture) post(action string, body map[string]string, code int) map[string]any {
	f.t.Helper()
	body["project_id"] = f.project
	return f.call("POST", "/api/tasks/restore-task/"+action, f.s.LoginToken(), true, body, code)
}
func (f *restoreFixture) write(name, body string) {
	f.t.Helper()
	f.call("POST", "/api/runtime/file", f.token, false, map[string]any{"name": "write", "call_id": core.NewID("call"), "args": map[string]string{"path": name, "content": body}}, 200)
}
func (f *restoreFixture) snapshot(stage string) {
	f.t.Helper()
	ctx := f.t.Context()
	tree, err := gitref.CaptureTurnRef(ctx, f.root, "restore-task", stage)
	f.must(err)
	st, err := gitref.InspectRestore(ctx, f.root)
	f.must(err)
	binding, err := f.db.ProjectBindingRevision(ctx, f.project)
	f.must(err)
	f.must(f.db.SaveTurnBoundary(ctx, "restore-task", stage, store.TurnBoundary{Tree: tree, Identity: st.Identity, Head: st.Head, Index: st.Index, Binding: binding}))
}
func (f *restoreFixture) finish() {
	f.t.Helper()
	f.snapshot("after")
	chains, err := f.db.NativePublications(f.t.Context(), "restore-task")
	f.must(err)
	h := &core.HandoffContract{SourceEmployeeID: "bot_frontend"}
	v := store.DeliveryVersion{Source: "post_tool_observation", EffectScope: "native_files", PathsComplete: true}
	for path, chain := range chains {
		h.ChangedFiles = append(h.ChangedFiles, path)
		v.Files = append(v.Files, store.FileObservation{Path: path, Exists: true, Type: "regular", SHA256: chain[len(chain)-1].AfterRawSHA256})
	}
	f.must(f.db.FinalizeDelivery(f.t.Context(), "restore-task", "restore-run", core.TaskCompleted, core.RunSettled, "original history", "", h, "", nil, v))
}
func setupRestore(t *testing.T, managed bool) *restoreFixture {
	t.Helper()
	s, db, broker := newNotificationFixture(t)
	ctx := t.Context()
	f := &restoreFixture{t: t, s: s, db: db, root: t.TempDir(), project: "proj_botsteam"}
	f.git("init", "-q")
	f.put("app.txt", "before\n")
	f.git("add", "app.txt")
	f.git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "initial")
	p, err := db.GetProject(ctx, f.project)
	f.must(err)
	p.RootPath = f.root
	f.must(db.UpsertProject(ctx, p))
	if managed {
		s.services.DataDir = t.TempDir()
		v := f.call("POST", "/api/projects/proj_botsteam/worktrees", s.LoginToken(), true, map[string]string{"scope": "owned"}, 200)
		f.root = v["path"].(string)
		f.project = "managed"
		p.ID = f.project
		p.RootPath = f.root
		f.must(db.UpsertProject(ctx, p))
	}
	f.must(broker.SetPolicy(permissions.Policy{ProjectID: f.project, Root: f.root, Capabilities: []string{"file_write"}}))
	f.must(db.CreateTask(ctx, &core.Task{ID: "restore-task", ProjectID: f.project, AssignedEmployeeID: "bot_frontend", Title: "restore", Mode: core.ModeDirect}))
	f.must(db.UpdateTaskStatus(ctx, "restore-task", core.TaskRunning))
	f.must(db.CreateRun(ctx, &core.Run{ID: "restore-run", TaskID: "restore-task", EmployeeID: "bot_frontend", Status: core.RunRunning}))
	f.snapshot("before")
	token, done := broker.Register(ctx, permissions.Run{ProjectID: f.project, Root: f.root, RunID: "restore-run", TaskID: "restore-task", EmployeeID: "bot_frontend"})
	t.Cleanup(done)
	f.token = token
	return f
}
func TestRestoreSharedFileRecoveryAndAuth(t *testing.T) {
	f := setupRestore(t, false)
	f.write("app.txt", "intermediate\n")
	f.write("app.txt", "after\n")
	f.finish()
	index, head := f.read(".git/index"), f.git("rev-parse", "HEAD")
	for _, hook := range []string{"pre-commit", "post-checkout", "reference-transaction", "post-index-change"} {
		f.must(os.WriteFile(filepath.Join(f.root, ".git/hooks", hook), []byte("#!/bin/sh\ntouch hook-ran\nexit 1\n"), 0700))
	}
	caps := f.call("GET", "/api/tasks/restore-task/restore-capabilities?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
	if caps["snapshot_state"] != "sealed" || caps["whole_turn"].(map[string]any)["allowed"] != false || caps["files"].([]any)[0].(map[string]any)["allowed"] != true {
		t.Fatal(caps)
	}
	f.call("POST", "/api/tasks/restore-task/restore", f.s.LoginToken(), false, nil, 403)
	f.call("POST", "/api/tasks/restore-task/restore", f.token, true, nil, 401)
	if r := f.post("restore-preview", map[string]string{"scope": "turn"}, 409); r["reason"] != "shared_workspace_read_only_turn_diff" {
		t.Fatal(r)
	}
	preview := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 200)
	if !strings.Contains(preview["diffs"].([]any)[0].(map[string]any)["diff"].(string), "+before") {
		t.Fatal(preview)
	}
	req := map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "request-1"}
	receipt := f.post("restore", req, 200)
	if f.read("app.txt") != "before\n" || receipt["state"] != "committed" {
		t.Fatal(receipt)
	}
	recovery := receipt["recovery_id"].(string)
	if again := f.post("restore", req, 200); again["recovery_id"] != recovery {
		t.Fatal("not idempotent")
	}
	f.call("GET", "/api/restore-operations/by-request/request-1", f.s.LoginToken(), false, nil, 200)
	f.git("-c", "core.hooksPath="+os.DevNull, "update-ref", "-d", gitref.RefPrefix+"restore-task/before")
	f.git("-c", "core.hooksPath="+os.DevNull, "update-ref", "-d", gitref.RefPrefix+"restore-task/after")
	undo := f.post("restore-preview", map[string]string{"recovery_id": recovery}, 200)
	f.post("restore/undo", map[string]string{"recovery_id": recovery, "preview_id": undo["preview_id"].(string), "request_id": "request-2"}, 200)
	if f.read("app.txt") != "after\n" || f.read(".git/index") != index || f.git("rev-parse", "HEAD") != head {
		t.Fatal("incorrect restoration or mutated git state")
	}
	if _, err := os.Stat(filepath.Join(f.root, "hook-ran")); !os.IsNotExist(err) {
		t.Fatal("hook fired")
	}
	task, err := f.db.GetTask(t.Context(), "restore-task")
	f.must(err)
	if task.ResultSummary != "original history" {
		t.Fatal("task history mutated")
	}
	events, err := f.db.ListEvents(t.Context(), task.ID, 0, 100)
	f.must(err)
	count := 0
	for _, ev := range events {
		if ev.Type == "turn_restored" {
			count++
		}
	}
	if count != 2 {
		t.Fatal("wrong event count", count)
	}
}
func TestRestoreRejectsMixedWritersAndPostPreviewConflicts(t *testing.T) {
	f := setupRestore(t, false)
	f.write("app.txt", "intermediate")
	f.put("app.txt", "external")
	f.write("app.txt", "after")
	f.write("created.txt", "new file")
	f.put("external.txt", "not owned")
	f.finish()
	for _, path := range []string{"app.txt", "external.txt"} {
		v := f.post("restore-preview", map[string]string{"scope": "file", "path": path}, 409)
		if v["reason"] != "untracked_or_external_edits" {
			t.Fatal(v)
		}
	}
	preview := f.post("restore-preview", map[string]string{"scope": "file", "path": "created.txt"}, 200)
	req := map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "conflict"}
	f.put("created.txt", "later edit")
	if v := f.post("restore", req, 409); v["reason"] != "file_modified_after_turn" || f.read("created.txt") != "later edit" {
		t.Fatal(v)
	}
	f.git("add", "created.txt")
	if v := f.post("restore", req, 409); v["reason"] != "index_changed" {
		t.Fatal(v)
	}
}
func TestRestoreManagedWholeTurnAndUndo(t *testing.T) {
	f := setupRestore(t, true)
	f.write("app.txt", "after")
	f.write("added.txt", "addition")
	f.finish()
	preview := f.post("restore-preview", map[string]string{"scope": "turn"}, 200)
	res := f.post("restore", map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "turn-one"}, 200)
	if res["applied"] != float64(2) || f.read("app.txt") != "before\n" {
		t.Fatal(res)
	}
	if _, err := os.Lstat(filepath.Join(f.root, "added.txt")); !os.IsNotExist(err) {
		t.Fatal("addition not removed")
	}
	id := res["recovery_id"].(string)
	undo := f.post("restore-preview", map[string]string{"recovery_id": id}, 200)
	f.post("restore/undo", map[string]string{"recovery_id": id, "preview_id": undo["preview_id"].(string), "request_id": "turn-two"}, 200)
	if f.read("added.txt") != "addition" || f.read("app.txt") != "after" {
		t.Fatal("undo failed")
	}
}
func TestRestoreBusyAndRecentAttention(t *testing.T) {
	f := setupRestore(t, false)
	f.write("app.txt", "after")
	f.finish()
	ctx := t.Context()
	task := &core.Task{ID: "active", ProjectID: f.project, AssignedEmployeeID: "bot_frontend", Title: "busy", Mode: core.ModeDirect}
	f.must(f.db.CreateTask(ctx, task))
	v := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 423)
	if v["reason"] != "active_sessions_running" {
		t.Fatal(v)
	}
	run := permissions.Run{ProjectID: f.project, Root: f.root, RunID: "question-run", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID}
	_, cleanup := f.s.services.Permissions.Register(ctx, run)
	defer cleanup()
	go func() { _ = f.s.services.Permissions.Ask(ctx, run, "shell", "private command", "private details") }()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		w := notifyLocal(f.s, "GET", "/api/conversations/recent?include_status=1", "")
		var rows []store.RecentStatus
		f.must(json.Unmarshal(w.Body.Bytes(), &rows))
		for _, row := range rows {
			if row.AttentionTaskID == task.ID && row.AttentionID != "" && row.Status == "needs_attention" && row.AttentionType == "permission" && !strings.Contains(w.Body.String(), "private command") {
				return
			}
		}
	}
	t.Fatal("missing scoped attention")
}

func TestRestoreProtectedPathsAndBusyCommand(t *testing.T) {
	f := setupRestore(t, false)
	ctx := t.Context()
	f.write("app.txt", "after")
	f.must(f.db.ReserveCommandJob(ctx, store.CommandJob{ID: "active-job", RunID: "restore-run", TaskID: "restore-task", ToolCallID: "cmd", Owner: store.CommandJobOwner{ProjectID: f.project, SessionKey: "test", EmployeeID: "bot_frontend"}}))
	f.must(f.db.StartCommandJob(ctx, "active-job", time.Now()))
	_, err := f.db.DetachCommandJob(ctx, "active-job")
	f.must(err)
	f.finish()
	req := map[string]string{"scope": "file", "path": "app.txt"}
	if res := f.post("restore-preview", req, 423); res["reason"] != "active_command_jobs" {
		t.Fatal(res)
	}
	exit := 0
	_, err = f.db.FinishCommandJob(ctx, "active-job", "exited", "", &exit, store.CommandJobTail{}, true)
	f.must(err)
	if res := f.post("restore-preview", req, 409); res["reason"] != "untracked_or_external_edits" {
		t.Fatal("untracked shell was trusted", res)
	}
	for _, name := range []string{".git/config", "../app.txt", ".env", "/etc/passwd"} {
		f.post("restore-preview", map[string]string{"scope": "file", "path": name}, 400)
	}
}
func TestRestoreRejectsLinksBeforeAnyPublication(t *testing.T) {
	f := setupRestore(t, true)
	f.write("app.txt", "after")
	f.write("new.txt", "new")
	f.finish()
	v := f.post("restore-preview", map[string]string{"scope": "turn"}, 200)
	outside := filepath.Join(t.TempDir(), "other")
	f.must(os.WriteFile(outside, []byte("new"), 0644))
	name := filepath.Join(f.root, "new.txt")
	f.must(os.Remove(name))
	f.must(os.Symlink(outside, name))
	req := map[string]string{"preview_id": v["preview_id"].(string), "request_id": "link-race"}
	if res := f.post("restore", req, 409); res["reason"] != "unsupported_file_type" {
		t.Fatal(res)
	}
	if f.read("app.txt") != "after" {
		t.Fatal("whole turn partially published before validation")
	}
	f.must(os.Remove(name))
	f.must(os.Link(outside, name))
	if res := f.post("restore", req, 409); res["reason"] != "unsupported_file_type" {
		t.Fatal(res)
	}
}
func TestRestoreUndoRejectsNewEditsAndPreviewReuse(t *testing.T) {
	f := setupRestore(t, false)
	f.write("app.txt", "after")
	f.finish()
	v := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 200)
	req := map[string]string{"preview_id": v["preview_id"].(string), "request_id": "apply-first"}
	id := f.post("restore", req, 200)["recovery_id"].(string)
	req["request_id"] = "replay"
	f.post("restore", req, 409)
	undo := f.post("restore-preview", map[string]string{"recovery_id": id}, 200)
	f.put("app.txt", "keep me")
	res := f.post("restore/undo", map[string]string{"preview_id": undo["preview_id"].(string), "request_id": "undo-after-edit", "recovery_id": id}, 409)
	if res["reason"] != "file_modified_after_turn" || f.read("app.txt") != "keep me" {
		t.Fatal(res)
	}
}
func TestRestoreUnavailableWorkspace(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	for _, kind := range []string{"unsupported_workspace", "not_git_repository", "snapshot_incomplete"} {
		t.Run(kind, func(t *testing.T) {
			p, err := db.GetProject(ctx, "proj_botsteam")
			notificationMust(t, err)
			p.ID = kind
			p.RootPath = t.TempDir()
			switch kind {
			case "unsupported_workspace":
				p.RootPath = ""
				p.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/fixture", RootIdentity: "device:inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
			case "snapshot_incomplete":
				notificationMust(t, exec.Command("git", "init", "-q", p.RootPath).Run())
			}
			notificationMust(t, db.UpsertProject(ctx, p))
			task := &core.Task{ID: "task_" + kind, ProjectID: p.ID, Title: kind, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
			notificationMust(t, db.CreateTask(ctx, task))
			notificationMust(t, db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
			w := notifyLocal(s, "GET", "/api/tasks/"+task.ID+"/restore-capabilities?project_id="+p.ID, "")
			var v restorePlan
			notificationMust(t, json.Unmarshal(w.Body.Bytes(), &v))
			if w.Code != 200 || v.WholeTurn.Allowed || v.Reason != kind {
				t.Fatal(w.Code, v)
			}
		})
	}
}

func TestDisplacedInodeSurvivesLateFDWrites(t *testing.T) {
	f := setupRestore(t, false)
	ctx := t.Context()
	file := filepath.Join(f.root, "app.txt")
	hold := func() *os.File { fd, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0); f.must(err); return fd }
	prior := hold()
	f.write("app.txt", "after\n")
	f.finish()
	native, err := f.db.NativePublications(ctx, "restore-task")
	f.must(err)
	if len(native["app.txt"]) != 1 {
		t.Fatal(native)
	}
	displaced := hold()
	preview := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 200)
	result := f.post("restore", map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "late-fd"}, 200)
	for _, fd := range []*os.File{prior, displaced} {
		_, err := fd.WriteString("external edit\n")
		f.must(err)
		f.must(fd.Sync())
		f.must(fd.Close())
	}
	vault, err := f.s.recoveryVault(ctx, f.root)
	f.must(err)
	defer vault.Close()
	entries, err := vault.ReadDir(-1)
	f.must(err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	object := result["preserved_objects"].([]any)[0].(string)
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(vault.Name(), entry.Name()))
		f.must(err)
		want := "before\nexternal edit\n"
		if entry.Name() == object {
			want = "after\nexternal edit\n"
		} else if !strings.HasPrefix(entry.Name(), "native-") {
			t.Fatal(entry.Name())
		}
		if string(data) != want {
			t.Fatal(string(data))
		}
	}
	if f.read("app.txt") != "before\n" {
		t.Fatal("late write reached active file")
	}
}

func TestRestoreInvalidatesHistoricalApproval(t *testing.T) {
	f := setupRestore(t, false)
	ctx := t.Context()
	f.write("app.txt", "after")
	gate := &core.Task{ID: "approved-gate", ParentID: "restore-task", ProjectID: f.project, AssignedEmployeeID: "bot_reviewer", Title: "review", ReadOnly: true, Kind: core.TaskKindReview, Mode: core.ModeDirect}
	f.must(f.db.CreateTask(ctx, gate))
	f.must(f.db.FinalizeTask(ctx, gate.ID, "", core.TaskCompleted, core.RunSettled, "APPROVE\nOriginal finding", "", nil))
	f.finish()
	evidence := func() map[string]any {
		return f.call("GET", "/api/tasks/restore-task/evidence?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
	}
	if v := evidence(); v["needs_reverify"] != false {
		t.Fatal(v)
	}
	preview := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 200)
	f.post("restore", map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "invalidate"}, 200)
	v := evidence()
	g := v["review_gates"].([]any)[0].(map[string]any)
	if v["needs_reverify"] != true || v["reverify_reason"] != "restored_after_verify" || v["restore_count"] != float64(1) || v["last_restored_at"] == nil || v["restored_paths"].([]any)[0] != "app.txt" || g["verdict"] != "APPROVE" || g["reason"] != "Original finding" || g["needs_reverify"] != true {
		t.Fatal(v)
	}
}
func TestRestoreRefusesUntrackedHistoricalTools(t *testing.T) {
	for _, raw := range []string{`{"toolName":"computer_action"}`, `{"toolName":"preview_service","args":{"action":"start"}}`, `{"toolName":"GenerateImages","args":{"output_path":"out.png"}}`, `{"toolName":"GenerateImages","args":{}}`, "missing version"} {
		t.Run(raw, func(t *testing.T) {
			f := setupRestore(t, false)
			f.write("app.txt", "after")
			if raw == "missing version" {
				f.snapshot("after")
				f.must(f.db.FinalizeTask(t.Context(), "restore-task", "restore-run", core.TaskCompleted, core.RunSettled, "done", "", nil))
			} else {
				_, err := f.db.RecordEvent(t.Context(), "restore-task", "restore-run", "tool_execution_start", raw)
				f.must(err)
				if strings.Contains(raw, "preview_service") {
					_, err = f.db.RecordEvent(t.Context(), "restore-task", "restore-run", "tool_execution_end", `{"toolName":"preview_service","args":{"action":"stop"}}`)
					f.must(err)
				}
				f.finish()
			}
			if got := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 409); got["reason"] != "untracked_or_external_edits" {
				t.Fatal(got)
			}
		})
	}
}

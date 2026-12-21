//go:build darwin || linux

package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

type workspaceFixture struct {
	*restoreFixture
	conv, route string
	b           core.ExecutionBinding
}

func workspaceTest(t *testing.T, enabled bool) *workspaceFixture {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workbench.db"))
	notificationMust(t, err)
	f := &restoreFixture{t: t, db: db, root: t.TempDir(), project: "proj_botsteam"}
	f.git("init", "-qb", "main")
	f.put("app.txt", "before\n")
	f.git("add", ".")
	f.git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "base")
	p, err := db.GetProject(ctx, f.project)
	f.must(err)
	p.RootPath = f.root
	f.must(db.UpsertProject(ctx, p))
	c, err := db.CreateConversation(ctx, p.ID, "Test")
	f.must(err)
	m := worktree.NewManager(dir)
	opts := engine.Options{Worktrees: m}
	if enabled {
		opts.PrepareManagedRun = func(context.Context, *core.Task, *core.Project, *core.Employee, string, core.ExecutionTarget) (engine.RunSetup, error) {
			return engine.RunSetup{}, errors.New("test must not launch Pi")
		}
	}
	e := engine.NewEngine(db, opts)
	t.Cleanup(func() { e.Close(context.Background()) })
	f.s = NewServer(db, e, nil)
	f.s.ConfigureServices(Services{DataDir: dir, Worktrees: m})
	return &workspaceFixture{restoreFixture: f, conv: c.ID, route: "/api/conversations/" + c.ID + "/workspace"}
}
func (f *workspaceFixture) send(action string, x map[string]any, status int) map[string]any {
	f.t.Helper()
	x["project_id"] = f.project
	return f.call("POST", f.route+"/"+action, f.s.LoginToken(), true, x, status)
}
func (f *workspaceFixture) create() {
	f.t.Helper()
	result := f.send("switch", map[string]any{"mode": "managed_worktree", "strategy": "create", "request_id": "create", "expected_selection_revision": 0}, 201)
	if result["mode"] != "managed_worktree" || result["selection_revision"] != float64(1) {
		f.t.Fatal(result)
	}
	b, err := f.db.LatestExecution(f.t.Context(), f.project, f.conv)
	f.must(err)
	f.b = b
}
func (f *workspaceFixture) preview(action, branch string) map[string]any {
	f.t.Helper()
	return f.send("finish-preview", map[string]any{"expected_selection_revision": 1, "action": action, "branch_name": branch, "binding_id": f.b.ID, "generation": 1}, 200)
}
func (f *workspaceFixture) confirm(p map[string]any) map[string]any {
	return map[string]any{"expected_selection_revision": 1, "action": p["action"], "branch_name": p["branch_name"], "binding_id": f.b.ID, "generation": 1, "request_id": "confirm", "preview_id": p["preview_id"], "confirm": true, "confirm_unmerged_files": p["unmerged_files"], "confirm_ignored_files": p["ignored_files"], "confirm_untracked_files": p["untracked_files"]}
}
func TestWorkspaceControlPlane(t *testing.T) {
	f := workspaceTest(t, false)
	x := map[string]any{"project_id": f.project, "mode": "managed_worktree", "strategy": "create", "request_id": "create", "expected_selection_revision": 0}
	f.call("POST", f.route+"/switch", f.s.LoginToken(), false, x, 403)
	f.call("POST", f.route+"/switch", "not-a-user", true, x, 401)
	if result := f.send("switch", x, 409); result["code"] != "managed_broker_unavailable" {
		t.Fatal(result)
	}
	if status := f.call("GET", f.route+"?project_id="+f.project, f.s.LoginToken(), false, nil, 200); status["supported"] != false || status["mode"] != "shared" {
		t.Fatal(status)
	}
	f = workspaceTest(t, true)
	f.put("dirty", "change")
	if v := f.send("switch", x, 409); v["code"] != "main_workspace_dirty" {
		t.Fatal(v)
	}
	f.must(os.Remove(filepath.Join(f.root, "dirty")))
	f.create()
	if res := f.send("switch", x, 200); res["state"] != "committed" {
		t.Fatal(res)
	}
	x = map[string]any{"mode": "shared", "binding_id": f.b.ID, "generation": 1, "request_id": "shared", "expected_selection_revision": 1}
	if res := f.send("switch", x, 200); res["mode"] != "shared" {
		t.Fatal(res)
	}
	x["mode"] = "managed_worktree"
	x["strategy"] = "resume"
	x["expected_selection_revision"] = 2
	if res := f.send("switch", x, 409); res["code"] != "request_id_reused" {
		t.Fatal(res)
	}
	x["request_id"] = "resume"
	if res := f.send("switch", x, 200); res["selection_revision"] != float64(3) {
		t.Fatal(res)
	}
}
func TestWorkspaceFinishAPI(t *testing.T) {
	for _, action := range []string{"merge", "branch", "discard"} {
		t.Run(action, func(t *testing.T) {
			f := workspaceTest(t, true)
			f.create()
			ctx := t.Context()
			root := f.b.CanonicalRoot
			f.must(os.WriteFile(filepath.Join(root, "app.txt"), []byte("workspace\n"), 0600))
			branch := ""
			if action == "branch" {
				branch = "delivery"
				f.put("app.txt", "dirty")
			}
			p := f.preview(action, branch)
			if p["unmerged_files"] != float64(1) {
				t.Fatal(p)
			}
			x := f.confirm(p)
			if action == "discard" {
				x["confirm_unmerged_files"] = 0
				if v := f.send("finish", x, 409); v["code"] != "discard_confirmation_mismatch" {
					t.Fatal(v)
				}
				x["confirm_unmerged_files"] = 1
			}
			result := f.send("finish", x, 200)
			if result["state"] != "committed" || result["cleanup_state"] != "removed" {
				t.Fatal(result)
			}
			if again := f.send("finish", x, 200); again["operation_id"] != result["operation_id"] {
				t.Fatal(again)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("worktree still exists")
			}
			xsel, err := f.db.ConversationExecution(ctx, f.project, f.conv)
			f.must(err)
			if xsel.Mode != "closed" {
				t.Fatal(xsel)
			}
			if action == "branch" && (f.read("app.txt") != "dirty" || f.git("show", "delivery:app.txt") != "workspace") {
				t.Fatal("incorrect branch")
			}
			if action == "merge" && f.read("app.txt") != "workspace\n" {
				t.Fatal("merge did not publish")
			}
			if action == "discard" && !strings.HasPrefix(f.read("app.txt"), "before") {
				t.Fatal("discard changed main")
			}
		})
	}
}

func TestWorkspaceManagedRestoreAndProtectedDelivery(t *testing.T) {
	f := workspaceTest(t, true)
	f.create()
	ctx := t.Context()
	db := f.db
	b := f.b
	task := &core.Task{ID: "restore-task", ProjectID: b.ProjectID, ConversationID: b.ConversationID, AssignedEmployeeID: "bot_frontend", Title: "managed restore", Mode: core.ModeDirect}
	f.must(db.CreateTask(ctx, task))
	f.must(db.UpdateTaskStatus(ctx, task.ID, core.TaskRunning))
	lease, err := db.AcquireExecutionLease(ctx, b, "fixture", "execute", time.Minute)
	f.must(err)
	run := &core.Run{ID: "restore-run", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
	f.must(db.CreateExecutionRun(ctx, run, lease))
	wt := *f.restoreFixture
	wt.root = b.CanonicalRoot
	wt.snapshot("before")
	seq, err := db.BeginNativePublication(ctx, b.ProjectID, run.EmployeeID, store.NativePublication{TaskID: task.ID, RunID: run.ID, Path: "app.txt", BeforeExists: true, AfterExists: true, BeforeRawSHA256: fileVersion([]byte("before\n")), AfterRawSHA256: fileVersion([]byte("after\n")), Mode: 0644})
	f.must(err)
	wt.put("app.txt", "after\n")
	f.must(db.ConfirmNativePublication(ctx, seq))
	wt.finish()
	f.must(db.ReleaseExecutionRun(ctx, run.ID, lease))
	f.must(db.ReleaseExecutionLease(ctx, lease, b.BaseCommit))
	preview := wt.post("restore-preview", map[string]string{"scope": "turn"}, 200)
	receipt := wt.post("restore", map[string]string{"preview_id": preview["preview_id"].(string), "request_id": "restore"}, 200)
	if wt.read("app.txt") != "before\n" || f.read("app.txt") != "before\n" {
		t.Fatal(receipt)
	}
	undo := wt.post("restore-preview", map[string]string{"recovery_id": receipt["recovery_id"].(string)}, 200)
	wt.post("restore/undo", map[string]string{"preview_id": undo["preview_id"].(string), "request_id": "undo", "recovery_id": receipt["recovery_id"].(string)}, 200)
	if wt.read("app.txt") != "after\n" || f.read("app.txt") != "before\n" {
		t.Fatal("wrong undo root")
	}
	if v := f.send("finish-preview", map[string]any{"binding_id": b.ID, "action": "discard", "generation": 1, "expected_selection_revision": 1}, 409); v["code"] != "recovery_points_protected" {
		t.Fatal(v)
	}
	branch := f.preview("branch", "protected")
	res := f.send("finish", f.confirm(branch), 200)
	if res["state"] != "committed" || res["cleanup_state"] != "retained_protected" || res["workspace_state"] != "retained" || res["reason"] != "recovery_points_protected" || f.git("show", "protected:app.txt") != "after" {
		t.Fatal(res)
	}
	if _, err = os.Stat(b.CanonicalRoot); err != nil {
		t.Fatal(err)
	}
	f.send("switch", map[string]any{"request_id": "shared", "expected_selection_revision": 1, "binding_id": b.ID, "generation": 1, "mode": "shared"}, 200)
	if res := wt.post("restore-preview", map[string]string{"scope": "turn"}, 409); res["reason"] != "workspace_binding_changed" {
		t.Fatal(res)
	}
}

func TestWorkspaceStalePreviewAndBusy(t *testing.T) {
	f := workspaceTest(t, true)
	f.create()
	root := f.b.CanonicalRoot
	f.must(os.WriteFile(filepath.Join(root, "new.txt"), []byte("new"), 0600))
	p := f.preview("discard", "")
	x := f.confirm(p)
	f.must(os.WriteFile(filepath.Join(root, "new.txt"), []byte("later"), 0600))
	if v := f.send("finish", x, 409); v["code"] != "preview_stale" {
		t.Fatal(v)
	}
	if data, err := os.ReadFile(filepath.Join(root, "new.txt")); err != nil || string(data) != "later" {
		t.Fatal(err)
	}
	ctx := t.Context()
	f.must(f.db.CreateTask(ctx, &core.Task{ID: "active", ProjectID: f.project, ConversationID: f.conv, Title: "busy", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}))
	if v := f.send("switch", map[string]any{"binding_id": f.b.ID, "generation": 1, "expected_selection_revision": 1, "mode": "shared", "request_id": "shared"}, 423); v["reason"] != "conversation_busy" {
		t.Fatal(v)
	}
	if err := f.db.DeleteHistory(ctx, f.project, f.conv); !errors.Is(err, store.ErrHistoryBusy) {
		t.Fatal(err)
	}
	f.must(f.db.UpdateTaskStatus(ctx, "active", core.TaskCompleted))
	if err := f.db.DeleteHistory(ctx, f.project, f.conv); !errors.Is(err, store.ErrHistoryBusy) {
		t.Fatal("unsettled workspace history deleted", err)
	}
}
func TestWorkspaceScriptApproval(t *testing.T) {
	f := workspaceTest(t, true)
	f.must(os.Mkdir(filepath.Join(f.root, ".botsteam"), 0700))
	f.put(".botsteam/worktree.json", `{"setup":"echo ok > setup.txt"}`)
	f.git("add", ".botsteam/worktree.json")
	f.git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "setup")
	f.create()
	if _, err := os.Stat(filepath.Join(f.b.CanonicalRoot, "setup.txt")); !os.IsNotExist(err) {
		t.Fatal("implicit setup")
	}
	status := f.call("GET", f.route+"?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
	sha := status["binding"].(map[string]any)["script_sha"].(string)
	x := map[string]any{"binding_id": f.b.ID, "generation": 1, "expected_selection_revision": 1, "confirm": true, "request_id": "setup", "script_sha": sha}
	f.send("setup", x, 403)
	f.call("POST", "/api/projects/"+f.project+"/worktrees/approve-script", f.s.LoginToken(), true, map[string]any{"script_sha": sha}, 200)
	if res := f.send("setup", x, 200); res["success"] != true {
		t.Fatal(res)
	}
	if data, err := os.ReadFile(filepath.Join(f.b.CanonicalRoot, "setup.txt")); err != nil || string(data) != "ok\n" {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "setup.txt")); !os.IsNotExist(err) {
		t.Fatal("setup in main")
	}
}
func TestWorkspaceDeliveryWithCleanupFailure(t *testing.T) {
	f := workspaceTest(t, true)
	f.create()
	f.must(os.WriteFile(filepath.Join(f.b.CanonicalRoot, "app.txt"), []byte("delivery"), 0600))
	f.git("worktree", "lock", f.b.CanonicalRoot)
	p := f.preview("branch", "locked")
	res := f.send("finish", f.confirm(p), 200)
	if res["state"] != "committed" || res["cleanup_state"] != "retained_cleanup_failed" || f.git("show", "locked:app.txt") != "delivery" {
		t.Fatal(res)
	}
	if replay := f.call("GET", "/api/workspace-operations/by-request/confirm", f.s.LoginToken(), false, nil, 200); replay["operation_id"] != res["operation_id"] || replay["state"] != "committed" {
		t.Fatal(replay)
	}
}

func TestWorkspaceReconcileDeliveryDoesNotReplay(t *testing.T) {
	f := workspaceTest(t, true)
	f.create()
	ctx := t.Context()
	b := f.b
	db := f.db
	f.must(os.WriteFile(filepath.Join(b.CanonicalRoot, "app.txt"), []byte("delivery"), 0600))
	preview := f.preview("branch", "recover")
	op, err := db.ExecutionOperation(ctx, preview["preview_id"].(string), false)
	f.must(err)
	var manifest finishManifest
	f.must(json.Unmarshal([]byte(op.ManifestJSON), &manifest))
	lease, err := db.AcquireExecutionLease(ctx, b, "crashed", "branch", time.Minute)
	f.must(err)
	f.must(db.ClaimWorkspaceFinish(ctx, lease, op, 1, "crash-request", "digest"))
	op, err = db.ExecutionOperation(ctx, op.ID, false)
	f.must(err)
	_, err = db.AcquireRepositoryLease(ctx, op.ID, time.Minute)
	f.must(err)
	f.must(db.AdvanceExecutionOperation(ctx, lease, op, "applying", "", ""))
	op.State = "applying"
	f.must(f.s.worktreeManager().Publish(ctx, b, manifest.Plan, op.ID))
	f.must(db.AdvanceExecutionOperation(ctx, lease, op, "needs_reconciliation", "", "operation_status_unknown"))
	f.must(db.TransitionExecutionBinding(ctx, lease, core.BindingQuarantined, "operation_status_unknown"))
	route := "/api/workspace-operations/" + op.ID + "/reconcile"
	x := map[string]any{"project_id": f.project, "confirm": true}
	f.call("POST", route, f.s.LoginToken(), false, x, 403)
	for range 2 {
		res := f.call("POST", route, f.s.LoginToken(), true, x, 200)
		if res["state"] != "committed" || res["workspace_state"] != "retained" || res["result_commit"] != manifest.Plan.Result {
			t.Fatal(res)
		}
	}
	if f.git("rev-parse", "recover") != manifest.Plan.Result || f.git("rev-parse", "HEAD") != b.BaseCommit {
		t.Fatal("replayed delivery")
	}
	if _, err = os.Stat(b.CanonicalRoot); err != nil {
		t.Fatal("reconcile removed workspace")
	}
}

package store

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestRemoteTargetSnapshotAndRestartQuarantine(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	w := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "authority-test", CanonicalRoot: "/srv/project", RootIdentity: "device:inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
	p := &core.Project{ID: "proj_remote_test", Name: "Remote", Mode: core.ModeLeader, LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_backend_senior", SettingsJSON: "{}", Workspace: w}
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.GetProject(ctx, p.ID)
	if err != nil || loaded.RootPath != "" || !w.SameTarget(loaded.Workspace) {
		t.Fatalf("remote root not preserved: %#v %v", loaded, err)
	}
	var version int
	if err = s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 3 {
		t.Fatalf("remote project must fence older builds with schema 3, got %d %v", version, err)
	}
	retarget := *loaded
	retarget.Workspace = nil
	if err = s.UpsertProject(ctx, &retarget); err == nil {
		t.Fatal("remote project silently retargeted to a local empty root")
	}
	root := &core.Task{ID: "task_remote_root", ProjectID: p.ID, Title: "root", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Status: core.TaskPending}
	if err = s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateTaskStatus(ctx, root.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "task_remote_child", ProjectID: p.ID, ParentID: root.ID, Title: "child", AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Status: core.TaskPending}
	if err = s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{root.ID, child.ID} {
		target, e := s.TaskWorkspace(ctx, id)
		if e != nil || !w.SameTarget(target) {
			t.Fatalf("target %s: %#v %v", id, target, e)
		}
	}
	run := &core.Run{ID: "run_remote", TaskID: root.ID, EmployeeID: "bot_leader", Status: core.RunStarting}
	if err = s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = s.ReserveRemoteExecution(ctx, RemoteExecution{RunID: run.ID, TaskID: root.ID, ProjectID: p.ID, AuthorityID: w.AuthorityID, Epoch: "1", Workspace: *w}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	observed, err := s.ListRemoteExecutions(ctx, w.AuthorityID)
	if err != nil || len(observed) != 1 || observed[0].State != "unknown" {
		t.Fatalf("quarantine lost: %#v %v", observed, err)
	}
	actual, err := s.GetTask(ctx, root.ID)
	if err != nil || actual.Status != core.TaskRunning {
		t.Fatalf("unknown was falsely settled: %#v %v", actual, err)
	}
	if err = s.CheckRemoteAvailable(ctx, w.AuthorityID); !errors.Is(err, ErrRemoteQuarantined) {
		t.Fatalf("unknown execution allowed: %v", err)
	}
	if err = s.SetRemoteExecutionState(ctx, run.ID, "old-epoch", "cleaned", json.RawMessage(`{"cleanup":"confirmed"}`)); err == nil {
		t.Fatal("stale cleanup accepted")
	}
	if err = s.SetRemoteExecutionState(ctx, run.ID, "1", "cleaned", nil); err == nil {
		t.Fatal("missing proof accepted")
	}
	if err = s.SetRemoteExecutionState(ctx, run.ID, "1", "cleaned", json.RawMessage(`{"cleanup":"confirmed"}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.CheckRemoteAvailable(ctx, w.AuthorityID); err != nil {
		t.Fatal(err)
	}
	local, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil || local == nil || local.Workspace != nil || local.RootPath == "" {
		t.Fatalf("legacy local project changed: %#v %v", local, err)
	}
}

func TestSSHProfilesNeverPersistCredentialsAndUseRevisionCAS(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	secret := &SSHProfileRecord{Config: json.RawMessage(`{"hostname":"example.test","password":"do-not-store"}`)}
	if err = s.SaveSSHProfile(ctx, secret); err == nil {
		t.Fatal("credential field persisted")
	}
	p := &SSHProfileRecord{Config: json.RawMessage(`{"hostname":"example.test","os":"linux","arch":"amd64","shell":"posix","install_path":"/home/dev/.botsteam-remote","sftp_path":"/home/dev/.botsteam-remote"}`)}
	if err = s.SaveSSHProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	old := *p
	if err = s.SaveSSHProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSSHProfile(ctx, &old); !errors.Is(err, ErrRemoteRevision) {
		t.Fatalf("stale save: %v", err)
	}
	list, err := s.ListSSHProfiles(ctx)
	if err != nil || len(list) != 1 || list[0].Revision != 2 {
		t.Fatalf("profiles %#v %v", list, err)
	}
}

// A running Run's fence moves to a replacement tool session exactly once and
// never for a settled or quarantined execution.
func TestRebindRemoteExecutionOnlyMovesARunningFence(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "rebind.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	workspace := core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "ssh-rebind", CanonicalRoot: "/srv/app", RootIdentity: "1:2", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.ID, project.RootPath, project.Workspace = "rebind-project", "", &workspace
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "rebind-task", ProjectID: project.ID, Title: "t", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, &core.Run{ID: "rebind-run", TaskID: task.ID, EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	if err = s.ReserveRemoteExecution(ctx, RemoteExecution{RunID: "rebind-run", TaskID: task.ID, ProjectID: project.ID, AuthorityID: workspace.AuthorityID, Epoch: "1:a", Workspace: workspace}); err != nil {
		t.Fatal(err)
	}
	if s.RebindRemoteExecution(ctx, "rebind-run", "1:a", "2:b") == nil {
		t.Fatal("moved a fence before the Run was running")
	}
	if err = s.SetRemoteExecutionState(ctx, "rebind-run", "1:a", "running", nil); err != nil {
		t.Fatal(err)
	}
	if s.RebindRemoteExecution(ctx, "rebind-run", "9:x", "2:b") == nil || s.RebindRemoteExecution(ctx, "rebind-run", "1:a", "1:a") == nil {
		t.Fatal("moved a fence that does not match")
	}
	if err = s.RebindRemoteExecution(ctx, "rebind-run", "1:a", "2:b"); err != nil {
		t.Fatal(err)
	}
	if s.SetRemoteExecutionState(ctx, "rebind-run", "1:a", "unknown", nil) == nil {
		t.Fatal("old fence still matches")
	}
	if err = s.SetRemoteExecutionState(ctx, "rebind-run", "2:b", "unknown", nil); err != nil {
		t.Fatal(err)
	}
	if s.RebindRemoteExecution(ctx, "rebind-run", "2:b", "3:c") == nil {
		t.Fatal("moved a quarantined fence")
	}
}

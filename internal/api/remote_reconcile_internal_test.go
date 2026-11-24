package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// A Run quarantined by a dropped SSH link (router reboot) must be retried by the
// backend itself, with backoff, instead of waiting for the user to open the
// SSH panel; a settled execution stops the retries.
func quarantinedStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "reconcile.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	workspace := core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "ssh-router-reboot", CanonicalRoot: "/srv/app", RootIdentity: "1:2", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.ID, project.RootPath, project.Workspace = "reconcile-project", "", &workspace
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "reconcile-task", ProjectID: project.ID, Title: "member", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, &core.Run{ID: "reconcile-run", TaskID: task.ID, EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	epoch := "1:" + strings.Repeat("d", 32)
	if err = s.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: "reconcile-run", TaskID: task.ID, ProjectID: project.ID, AuthorityID: workspace.AuthorityID, Epoch: epoch, Workspace: workspace}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetRemoteExecutionState(ctx, "reconcile-run", epoch, "unknown", nil); err != nil {
		t.Fatal(err)
	}
	return s, epoch
}

func TestRemoteReconcilerBacksOffUntilSettled(t *testing.T) {
	s, epoch := quarantinedStore(t)
	old := reconcileAuthorityStep
	t.Cleanup(func() { reconcileAuthorityStep = old })
	calls, succeed := 0, false
	reconcileAuthorityStep = func(_ *Server, _ context.Context, authority string, rows []store.RemoteExecution) bool {
		if authority != "ssh-router-reboot" || len(rows) != 1 || rows[0].RunID != "reconcile-run" {
			t.Fatalf("wrong work: %s %+v", authority, rows)
		}
		calls++
		return succeed
	}
	srv := &Server{store: s}
	r := &remoteReconciler{next: map[string]time.Time{}, failures: map[string]int{}}
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	if wait := srv.reconcilePass(ctx, r, t0); calls != 1 || wait != remoteReconcileDelays[0] {
		t.Fatalf("first pass: calls=%d wait=%v", calls, wait)
	}
	if wait := srv.reconcilePass(ctx, r, t0.Add(time.Second)); calls != 1 || wait != remoteReconcileDelays[0]-time.Second {
		t.Fatalf("retried before backoff elapsed: calls=%d wait=%v", calls, wait)
	}
	at := t0.Add(remoteReconcileDelays[0])
	for i := 1; i < len(remoteReconcileDelays)+2; i++ {
		want := remoteReconcileDelays[min(i, len(remoteReconcileDelays)-1)]
		wait := srv.reconcilePass(ctx, r, at)
		if calls != i+1 || wait != min(want, remoteReconcileIdle) {
			t.Fatalf("pass %d: calls=%d wait=%v want %v", i, calls, wait, want)
		}
		if r.next["ssh-router-reboot"] != at.Add(want) {
			t.Fatalf("pass %d: next attempt %v, want %v", i, r.next["ssh-router-reboot"], at.Add(want))
		}
		at = at.Add(want)
	}
	succeed = true
	if wait := srv.reconcilePass(ctx, r, at); wait != remoteReconcileIdle || len(r.next) != 0 || len(r.failures) != 0 {
		t.Fatalf("success kept backoff: wait=%v %+v", wait, r)
	}
	// Once the engine settles the execution, nothing is pending and no attempt runs.
	receipt, _ := json.Marshal(map[string]any{"cleanup": "confirmed"})
	if err := s.SetRemoteExecutionState(ctx, "reconcile-run", epoch, "cleaned", receipt); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, "reconcile-run", core.RunAborted, 130, "settled"); err != nil {
		t.Fatal(err)
	}
	before := calls
	if wait := srv.reconcilePass(ctx, r, at.Add(time.Hour)); calls != before || wait != remoteReconcileIdle {
		t.Fatalf("settled execution retried: calls=%d wait=%v", calls, wait)
	}
}

func TestRemoteReconcileReconnectsWithoutUserAction(t *testing.T) {
	s, _ := quarantinedStore(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Manager.Close()
	oldAttempt, oldDelays := reconnectAttempt, reconnectRetryDelays
	t.Cleanup(func() { reconnectAttempt, reconnectRetryDelays = oldAttempt, oldDelays })
	reconnectRetryDelays = nil
	var dialed []string
	reconnectAttempt = func(_ *Server, _ context.Context, authority string) error {
		dialed = append(dialed, authority)
		return fmt.Errorf("%w: SSH TCP connection failed", remotessh.ErrOffline)
	}
	srv := &Server{store: s}
	srv.services.Remote = svc
	rows, err := s.ListRemoteExecutions(context.Background(), "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("%+v %v", rows, err)
	}
	if srv.reconcileAuthority(context.Background(), "ssh-router-reboot", rows) {
		t.Fatal("offline host reported as reconciled")
	}
	// The failure cool-down applies to page loads, not to this paced retry.
	if srv.reconcileAuthority(context.Background(), "ssh-router-reboot", rows) {
		t.Fatal("offline host reported as reconciled")
	}
	if len(dialed) != 2 || dialed[0] != "ssh-router-reboot" {
		t.Fatalf("background reconnect not attempted each pass: %v", dialed)
	}
	if err = s.CheckRemoteAvailable(context.Background(), "ssh-router-reboot"); err == nil {
		t.Fatal("quarantine cleared without a receipt")
	}
}

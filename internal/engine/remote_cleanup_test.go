package engine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func remoteCleanupFixture(t *testing.T, cleaned bool) (*Engine, *store.Store, *core.Task, string, json.RawMessage, *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	t.Cleanup(func() { e.Close(ctx); s.Close() })
	workspace := core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture-host", CanonicalRoot: "/srv/project", RootIdentity: "root-inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.ID = "cleanup-project"
	project.RootPath = ""
	project.Workspace = &workspace
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "cleanup-task", ProjectID: project.ID, Title: "Interrupted remote task", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, &core.Run{ID: "cleanup-run", TaskID: task.ID, EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	nonce := strings.Repeat("a", 32)
	epoch := "2:" + nonce
	raw, _ := json.Marshal(map[string]any{"cleanup": "confirmed", "run_handle": "cleanup-run", "run_nonce": nonce, "epoch": 2})
	if err = s.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: "cleanup-run", TaskID: task.ID, ProjectID: task.ProjectID, AuthorityID: workspace.AuthorityID, Epoch: epoch, Workspace: workspace}); err != nil {
		t.Fatal(err)
	}
	state := "unknown"
	var receipt json.RawMessage
	if cleaned {
		state = "cleaned"
		receipt = raw
	}
	if err = s.SetRemoteExecutionState(ctx, "cleanup-run", epoch, state, receipt); err != nil {
		t.Fatal(err)
	}
	// The user's terminal decision arrives before asynchronous process cleanup.
	if err = s.FinalizeTask(ctx, task.ID, "", core.TaskCancelled, core.RunAborted, "User stopped", "", nil); err != nil {
		t.Fatal(err)
	}
	released := &atomic.Int32{}
	e.retainRemoteReservation(task.ID, func() { released.Add(1) })
	return e, s, task, epoch, raw, released
}

func TestRemoteCleanupReceiptFinalizesCancelledAndLegacyCleanedRun(t *testing.T) {
	for _, cleaned := range []bool{false, true} {
		name := "unknown"
		if cleaned {
			name = "legacy-cleaned-unfinished"
		}
		t.Run(name, func(t *testing.T) {
			e, s, task, epoch, raw, released := remoteCleanupFixture(t, cleaned)
			ctx := context.Background()
			if runs, jobs, cleanup := e.RuntimeActivity(); runs != 0 || jobs != 0 || cleanup != 1 {
				t.Fatalf("quarantine presented as live work: runs=%d jobs=%d cleanup=%d", runs, jobs, cleanup)
			}
			rows, err := s.ListRemoteExecutions(ctx, "fixture-host")
			if err != nil || len(rows) != 1 || !rows[0].LocalUnsettled {
				t.Fatalf("unsettled row: %+v %v", rows, err)
			}
			if err = e.ResolveRemoteCleanup(ctx, "cleanup-run", epoch, raw); err != nil {
				t.Fatal(err)
			}
			run, err := s.GetLatestRunByTask(ctx, task.ID)
			if err != nil || run.FinishedAt == nil || run.Status != core.RunAborted {
				t.Fatalf("run not closed: %+v %v", run, err)
			}
			got, _ := s.GetTask(ctx, task.ID)
			if got.Status != core.TaskCancelled || got.ResultSummary != "User stopped" {
				t.Fatalf("user decision overwritten: %+v", got)
			}
			if err = s.CheckRemoteAvailable(ctx, "fixture-host"); err != nil {
				t.Fatal(err)
			}
			rows, err = s.ListRemoteExecutions(ctx, "fixture-host")
			if err != nil || len(rows) != 0 {
				t.Fatalf("settled run still exposed: %+v %v", rows, err)
			}
			if released.Load() != 1 {
				t.Fatal("reservation not released exactly once")
			}
			if err = e.ResolveRemoteCleanup(ctx, "cleanup-run", epoch, raw); err == nil {
				t.Fatal("stale reconciliation accepted")
			}
			if released.Load() != 1 {
				t.Fatal("reservation released twice")
			}
		})
	}
}

func TestRemoteCleanupRejectsMissingMismatchedAndLiveProof(t *testing.T) {
	e, s, task, epoch, raw, released := remoteCleanupFixture(t, false)
	ctx := context.Background()
	for _, bad := range []json.RawMessage{nil, json.RawMessage(`{}`), json.RawMessage(strings.Replace(string(raw), `"confirmed"`, `"unknown"`, 1)), json.RawMessage(strings.Replace(string(raw), `"cleanup-run"`, `"other-run"`, 1)), json.RawMessage(strings.Replace(string(raw), `"epoch":2`, `"epoch":3`, 1)), json.RawMessage(strings.Replace(string(raw), strings.Repeat("a", 32), strings.Repeat("b", 32), 1))} {
		if err := e.ResolveRemoteCleanup(ctx, "cleanup-run", epoch, bad); err == nil {
			t.Fatalf("bad proof accepted: %s", bad)
		}
	}
	e.jobs[task.ID] = &job{}
	if err := e.ResolveRemoteCleanup(ctx, "cleanup-run", epoch, raw); err == nil {
		t.Fatal("live local process was cleared")
	}
	delete(e.jobs, task.ID)
	if err := e.AcknowledgeRemoteCleanup(ctx, "cleanup-run", epoch, false); err == nil {
		t.Fatal("automatic manual acknowledgement accepted")
	}
	if err := s.CheckRemoteAvailable(ctx, "fixture-host"); !errors.Is(err, store.ErrRemoteQuarantined) {
		t.Fatalf("quarantine lost: %v", err)
	}
	run, _ := s.GetLatestRunByTask(ctx, task.ID)
	if run.FinishedAt != nil || released.Load() != 0 {
		t.Fatal("invalid proof changed local lifecycle")
	}
}

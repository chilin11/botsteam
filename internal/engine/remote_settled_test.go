package engine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A member whose turn finished just as the SSH link dropped must, once the
// helper's receipt confirms cleanup, deliver its real reply (so dependents and
// the Leader continue) instead of an "interrupted, no verified result" stub.
func settledFixture(t *testing.T) (*Engine, *store.Store, *core.Task, string, json.RawMessage) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "settled.db"))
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
	project.ID, project.RootPath, project.Workspace = "settled-project", "", &workspace
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "settled-task", ProjectID: project.ID, Title: "Review NAS flow", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateTaskStatus(ctx, task.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, &core.Run{ID: "settled-run", TaskID: task.ID, EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	nonce := strings.Repeat("c", 32)
	epoch := "1:" + nonce
	if err = s.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: "settled-run", TaskID: task.ID, ProjectID: project.ID, AuthorityID: workspace.AuthorityID, Epoch: epoch, Workspace: workspace}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetRemoteExecutionState(ctx, "settled-run", epoch, "running", nil); err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(map[string]any{"cleanup": "confirmed", "run_handle": "settled-run", "run_nonce": nonce, "epoch": 1})
	return e, s, task, epoch, receipt
}

func quarantine(t *testing.T, e *Engine, task *core.Task, epoch string, settled json.RawMessage) {
	t.Helper()
	e.markRemoteUnknown(task.ID, "fixture-host")
	e.retainRemoteReservation(task.ID, nil)
	if err := e.persistRemoteUnknown(context.Background(), task, "settled-run", epoch, settled); !errors.Is(err, errRemoteQuarantined) {
		t.Fatalf("quarantine not reported: %v", err)
	}
}

func TestRemoteSettledReplySurvivesLostCleanupReceipt(t *testing.T) {
	e, s, task, epoch, receipt := settledFixture(t)
	ctx := context.Background()
	reply := "Verified the NAS share picker.\n\nDetails: web/admin.js keeps share names untrimmed."
	quarantine(t, e, task, epoch, remoteSettledOutcome(task, "bot_leader", reply, "", newObservedChanges("")))
	if err := s.CheckRemoteAvailable(ctx, "fixture-host"); !errors.Is(err, store.ErrRemoteQuarantined) {
		t.Fatalf("settled outcome must not clear quarantine by itself: %v", err)
	}
	if got, _ := s.GetTask(ctx, task.ID); got.Status != core.TaskRunning {
		t.Fatalf("task finalized before cleanup was confirmed: %s", got.Status)
	}
	if err := e.ResolveRemoteCleanup(ctx, "settled-run", epoch, receipt); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, task.ID)
	if got.Status != core.TaskCompleted || !strings.HasPrefix(got.ResultSummary, "Verified the NAS share picker.") {
		t.Fatalf("real outcome not applied: %+v", got)
	}
	run, err := s.GetLatestRunByTask(ctx, task.ID)
	if err != nil || run.Status != core.RunSettled || run.FinishedAt == nil {
		t.Fatalf("run not settled: %+v %v", run, err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == "task_completed" {
			var out struct{ Reply string }
			found = json.Unmarshal([]byte(ev.Payload), &out) == nil && out.Reply == reply
		}
	}
	if !found {
		t.Fatal("full final reply missing from terminal event")
	}
	if err = s.CheckRemoteAvailable(ctx, "fixture-host"); err != nil {
		t.Fatalf("quarantine kept after receipt: %v", err)
	}
}

func TestRemoteUnsettledRunStillInterruptedAfterReceipt(t *testing.T) {
	e, s, task, epoch, receipt := settledFixture(t)
	ctx := context.Background()
	quarantine(t, e, task, epoch, nil)
	if err := e.ResolveRemoteCleanup(ctx, "settled-run", epoch, receipt); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, task.ID); got.Status != core.TaskInterrupted || !strings.HasPrefix(got.ResultSummary, "[WIP]") {
		t.Fatalf("unfinished turn presented as complete: %+v", got)
	}
}

func TestRemoteSettledReplyUsedOnManualAcknowledgement(t *testing.T) {
	e, s, task, epoch, _ := settledFixture(t)
	ctx := context.Background()
	quarantine(t, e, task, epoch, remoteSettledOutcome(task, "bot_leader", "Done.", "", newObservedChanges("")))
	if err := e.AcknowledgeRemoteCleanup(ctx, "settled-run", epoch, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, task.ID); got.Status != core.TaskCompleted || got.ResultSummary != "Done." {
		t.Fatalf("settled reply ignored: %+v", got)
	}
}

func TestDecodeRemoteSettledRejectsUnsafeOutcomes(t *testing.T) {
	for _, raw := range []string{``, `{}`, `{"status":"completed","run_status":"aborted","handoff":{}}`, `{"status":"interrupted","run_status":"settled","handoff":{}}`, `{"status":"completed","run_status":"settled"}`} {
		if _, ok := decodeRemoteSettled(json.RawMessage(raw)); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
}

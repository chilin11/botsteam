package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestLocalSSHSessionIsolatesLegacyRemoteCheckpointAndResumesLocalHistory(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	task := &core.Task{ID: "task-ssh-local", ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "Remote work"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	old := e.planSessionForWorkspace(ctx, task, emp, true)
	if err = old.writeMarker(sessionMarker{TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	plan := e.planLocalSSHSession(ctx, task, emp)
	if plan.remote || plan.kind != sessionFresh || plan.file != "" || plan.dir == old.dir || !strings.HasPrefix(filepath.Base(plan.dir), "ssh-") {
		t.Fatalf("wrong local plan: %+v", plan)
	}
	if err = plan.writeMarker(sessionMarker{TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(plan.dir, "history_"+plan.id+".jsonl")
	if err = os.WriteFile(history, []byte("private local history"), 0600); err != nil {
		t.Fatal(err)
	}
	next := e.planLocalSSHSession(ctx, task, emp)
	if next.kind != sessionDelegated || next.file != history || next.id != plan.id {
		t.Fatalf("not resumed locally: %+v", next)
	}
	if _, err = os.Stat(filepath.Join(old.dir, markerFile)); err != nil {
		t.Fatal("legacy checkpoint changed", err)
	}
	os.Remove(history)
	missing := e.planLocalSSHSession(ctx, task, emp)
	if missing.kind != sessionFresh || missing.reason != "history_missing" || missing.id == plan.id {
		t.Fatalf("missing history falsely resumed: %+v", missing)
	}
}

package store_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"path/filepath"
	"testing"
)

func TestInterruptControlPersistsAndWinsSuccessRace(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "controls.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	parent := &core.Task{ID: "parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Parent"}
	child := &core.Task{ID: "child", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Child"}
	for _, task := range []*core.Task{parent, child} {
		if err = s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.InterruptControl(ctx, child.ID, "", "User interrupted")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.InterruptControl(ctx, child.ID, "", "Duplicate click")
	if err != nil || second.Revision != first.Revision {
		t.Fatal("interruption not idempotent", err)
	}
	if err = s.FinalizeTask(ctx, child.ID, "", core.TaskCompleted, core.RunSettled, "Partial bytes", "", nil); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.GetTask(ctx, child.ID)
	if latest.Status != core.TaskCancelled {
		t.Fatal("success race erased interruption")
	}
	s.Close()
	s, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	control, err := s.TaskControl(ctx, parent.ID)
	if err != nil || !control.DispatchPaused {
		t.Fatal("restart lost dispatch pause", control, err)
	}
}

package store

import (
	"botsteam/internal/core"
	"errors"
	"path/filepath"
	"testing"
)

func TestDispatchSnapshotRejectsChangedDependencyAndChildSet(t *testing.T) {
	ctx := t.Context()
	s, err := Open(filepath.Join(t.TempDir(), "dispatch.db"))
	execOK(t, err)
	defer s.Close()
	historySQL(t, s, `UPDATE employees SET provider_id='offline',model_id='offline-model'`)
	root := &core.Task{ID: "parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "parent"}
	execOK(t, s.CreateTask(ctx, root))
	root, err = s.GetTask(ctx, root.ID)
	execOK(t, err)
	child := func(id string) *core.Task {
		return &core.Task{ID: id, ParentID: root.ID, ProjectID: root.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id}
	}
	dep := child("source")
	execOK(t, s.CreateTask(ctx, dep))
	execOK(t, s.FinalizeTask(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil))
	next := child("next")
	next.DependencyTaskIDs = []string{dep.ID}
	snapshot := func() *DispatchSnapshot {
		d, err := s.ReadDispatchSnapshot(ctx, root, next.DependencyTaskIDs)
		execOK(t, err)
		return d
	}
	commit := func(d *DispatchSnapshot) error {
		_, err := s.CommitDispatch(ctx, d, []*core.Task{next}, `{"plan_id":"test","request_hash":"one"}`)
		return err
	}
	d := snapshot()
	execOK(t, s.SaveHandoff(ctx, &core.HandoffContract{SourceTaskID: dep.ID, SourceEmployeeID: dep.AssignedEmployeeID, Summary: "updated"}))
	if err := commit(d); !errors.Is(err, ErrPlanStale) {
		t.Fatal("changed handoff", err)
	}
	d = snapshot()
	execOK(t, s.CreateTask(ctx, child("other")))
	if err := commit(d); !errors.Is(err, ErrPlanStale) {
		t.Fatal("changed children", err)
	}
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id='next'`, 0)
	historyCount(t, s, `SELECT count(*) FROM events WHERE type='team_plan'`, 0)
	d = snapshot()
	execOK(t, commit(d))
	prior, err := s.CommitDispatch(ctx, d, []*core.Task{child("replay")}, `{"plan_id":"test","request_hash":"one"}`)
	if err != nil || prior == "" {
		t.Fatal("missing replay receipt", err)
	}
	if _, err = s.CommitDispatch(ctx, d, []*core.Task{child("changed")}, `{"plan_id":"test","request_hash":"two"}`); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("changed replay", err)
	}
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id IN ('replay','changed')`, 0)
	historyCount(t, s, `SELECT count(*) FROM events WHERE type='team_plan'`, 1)
}

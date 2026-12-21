package store

import (
	"botsteam/internal/core"
	"path/filepath"
	"testing"
)

func TestEventWakeCommitRollbackIsolationAndSlowConsumer(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "wake.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reader, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	const project = "proj_botsteam"
	p := relinkTestProject("other", t.TempDir())
	if err = s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	a, stop := s.SubscribeEventWake(project)
	defer stop()
	slow, done := s.SubscribeEventWake(project)
	defer done()
	other, unsub := s.SubscribeEventWake(p.ID)
	defer unsub()
	independent, release := reader.SubscribeEventWake(project)
	defer release()
	for _, id := range []string{project, p.ID} {
		if err = s.CreateTask(ctx, &core.Task{ID: id, ProjectID: id, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, commit := range []bool{false, true} {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err = controlEvent(ctx, tx, project, "test", 1); err != nil {
			t.Fatal(err)
		}
		if id, err := reader.LatestEventIDForProject(ctx, project); err != nil || id != 0 || len(a) != 0 {
			t.Fatal(id, err, len(a))
		}
		if !commit {
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = s.commitEvents(ctx, tx, project); err == nil || len(a) != 0 {
				t.Fatal("rollback signaled")
			}
			continue
		}
		if err = s.commitEvents(ctx, tx, project); err != nil {
			t.Fatal(err)
		}
	}
	if len(a) != 1 || len(other) != 0 || len(independent) != 0 {
		t.Fatal("wrong delivery")
	}
	<-a
	if id, err := reader.LatestEventIDForProject(ctx, project); err != nil || id == 0 {
		t.Fatal(id, err)
	}
	for i := 0; i < 100; i++ {
		if _, err = s.RecordEvent(ctx, project, "", "delta", "text"); err != nil {
			t.Fatal(err)
		}
	}
	if len(a) != 1 || len(slow) != 1 || len(other) != 0 {
		t.Fatal("not coalesced")
	}
	<-a
	if err = s.InterruptControls(ctx, []string{project, "missing"}, "stop"); err == nil || len(a) != 0 {
		t.Fatal("failed transaction signaled")
	}
	if err = s.InterruptControls(ctx, []string{project, p.ID}, "stop"); err != nil || len(a) != 1 || len(other) != 1 {
		t.Fatal(err, len(a), len(other))
	}
	<-a
	<-other
	if err = s.InterruptControls(ctx, []string{project, p.ID}, "stop"); err != nil || len(a) != 0 || len(other) != 0 {
		t.Fatal("no-op signaled", err)
	}
	stop()
	stop()
	<-slow
	if err = s.FinalizeTask(ctx, project, "", core.TaskCancelled, core.RunAborted, "", "", nil); err != nil || len(a) != 0 || len(slow) != 1 {
		t.Fatal(err, len(a), len(slow))
	}
}

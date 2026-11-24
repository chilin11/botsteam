package engine

import (
	"context"
	"errors"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestRemoteMemoryFenceWhenUnknownPersistenceFails(t *testing.T) {
	e, s, task, epoch, _, _ := remoteCleanupFixture(t, false)
	ctx := context.Background()
	if err := s.SetRemoteExecutionState(ctx, "cleanup-run", epoch, "running", nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProject(ctx, task.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	// Match attempt cleanup: mark immediately when remote proof fails, before
	// a possibly expired cleanup context is used for persistence.
	e.markRemoteUnknown(task.ID, p.Workspace.AuthorityID)
	expired, cancel := context.WithCancel(ctx)
	cancel()
	if err = e.persistRemoteUnknown(expired, task, "cleanup-run", epoch, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected persistence failure: %v", err)
	}
	if err = s.CheckRemoteAvailable(ctx, p.Workspace.AuthorityID); err != nil {
		t.Fatalf("fixture unexpectedly persisted unknown: %v", err)
	}
	if err = e.checkRemoteTaskTarget(ctx, &core.Task{ID: "different-task"}, p); !errors.Is(err, store.ErrRemoteQuarantined) {
		t.Fatalf("memory fence bypassed: %v", err)
	}
	if e.remoteAuthorityQuarantined("different-authority") {
		t.Fatal("other authority was blocked")
	}
	e.releaseRemoteReservation(task.ID)
	if e.remoteAuthorityQuarantined(p.Workspace.AuthorityID) {
		t.Fatal("resolved authority remained fenced")
	}
}

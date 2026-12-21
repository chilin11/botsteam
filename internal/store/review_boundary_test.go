package store_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"path/filepath"
	"testing"
)

func TestReviewBeforeIsNotTurnBoundaryPair(t *testing.T) {
	ctx := t.Context()
	s, err := store.Open(filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	parent := &core.Task{ID: "parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "parent"}
	if err := s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	b := store.TurnBoundary{Tree: "before", Binding: 4, Head: "head", Identity: "identity", Index: "index"}
	if err := s.SaveTurnBoundary(ctx, parent.ID, "before", b); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ReviewBefore(ctx, parent.ID); err != nil || got != b {
		t.Fatal(got, err)
	}
	if _, _, err := s.TurnBoundaries(ctx, parent.ID); err == nil {
		t.Fatal("invented after")
	}
	if _, err := s.RecordEvent(ctx, parent.ID, "", "tool_execution_start", `{"toolName":"edit"}`); err != nil {
		t.Fatal(err)
	}
	if busy, writes, err := s.ReviewActivity(ctx, parent.ProjectID, parent.ID, "gate"); err != nil || busy || !writes {
		t.Fatal(busy, writes, err)
	}
}

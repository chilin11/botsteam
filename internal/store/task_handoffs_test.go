package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// The batched read returns exactly what GetTask attaches, across batch bounds.
func TestTaskHandoffsMatchGetTask(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "handoffs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ids := []string{}
	for i := 0; i < 503; i++ {
		id := fmt.Sprintf("task-%03d", i)
		ids = append(ids, id)
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id}); err != nil {
			t.Fatal(err)
		}
		if i%2 == 1 { // odd tasks keep no handoff
			continue
		}
		h := &core.HandoffContract{SourceTaskID: id, SourceEmployeeID: "bot_frontend", Summary: "done " + id, Headline: "h", ChangedFiles: []string{id + ".go"}, TestEvidence: "ok"}
		if err := s.SaveHandoff(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.TaskHandoffs(ctx, append(ids, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 252 {
		t.Fatalf("handoffs = %d, want 252", len(got))
	}
	for _, id := range ids {
		task, err := s.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(task.Handoff, got[id]) {
			t.Fatalf("%s: batched %+v != GetTask %+v", id, got[id], task.Handoff)
		}
	}
	if empty, err := s.TaskHandoffs(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty lookup: %v %v", empty, err)
	}
}

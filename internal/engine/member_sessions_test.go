package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestMemberSessionIdleRolloverPreservesHistory(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "member.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	parent := &core.Task{ID: "task_parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "One round"}
	child := &core.Task{ID: "task_child", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Implement"}
	next := *child
	next.ID, next.Title = "task_rework", "Fix acceptance"
	for _, task := range []*core.Task{parent, child, &next} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	first := e.planSession(ctx, child, emp)
	if err := first.writeMarker(sessionMarker{TaskID: child.ID, WorkItem: child.ParentID}); err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(first.dir, "old_"+first.id+".jsonl")
	if err := os.WriteFile(history, []byte("old history must remain"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.release()
	if err := s.UpdateTaskStatus(ctx, child.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	checkpoint := func(at time.Time) {
		t.Helper()
		raw, err := json.Marshal(sessionMarker{TaskID: child.ID, WorkItem: child.ParentID, SessionID: first.id, UpdatedAt: at.UTC().Format(time.RFC3339Nano)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(first.dir, markerFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(history, at, at); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint(time.Now().Add(-59 * time.Minute))
	warm := e.planSession(ctx, &next, emp)
	if warm.kind != sessionNewTurn || warm.id != first.id || warm.file != history {
		t.Fatalf("warm same-round history was not reused: %+v", warm)
	}
	warm.release()

	checkpoint(time.Now().Add(-61 * time.Minute))
	fresh := e.planSession(ctx, &next, emp)
	if fresh.kind != sessionFresh || fresh.file != "" || fresh.id == first.id || fresh.dir != first.dir || fresh.marker.TaskID != "" {
		t.Fatalf("expired history was replayed: %+v", fresh)
	}
	if raw, err := os.ReadFile(history); err != nil || string(raw) != "old history must remain" {
		t.Fatal("rollover modified or removed old history", err)
	}
	parallel := e.planSession(ctx, &next, emp)
	if !parallel.taskScope || parallel.dir == fresh.dir || parallel.release != nil {
		t.Fatal("rollover lost the exclusive member claim")
	}
	newHistory := filepath.Join(fresh.dir, "new_"+fresh.id+".jsonl")
	if err := os.WriteFile(newHistory, []byte("current history"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fresh.writeMarker(sessionMarker{TaskID: next.ID}); err != nil {
		t.Fatal(err)
	}
	fresh.release()
	// A later plan/restart must select the new ID, never the lexically later old file.
	resumed := e.planSession(ctx, &next, emp)
	defer resumed.release()
	if resumed.kind != sessionDelegated || resumed.id != fresh.id || resumed.file != newHistory {
		t.Fatalf("rolled-over checkpoint did not select the new history: %+v", resumed)
	}
}

func TestMemberSessionExpiryUsesHistoryNotDirectoryMtime(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name string
		age  time.Duration
		want bool
	}{
		{"warm", time.Hour - time.Second, false},
		{"limit", time.Hour, true},
		{"expired", time.Hour + time.Second, true},
		{"clock_rollback", -time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := sessionPlan{marker: sessionMarker{UpdatedAt: now.Add(-tc.age).UTC().Format(time.RFC3339Nano)}}
			if got := plan.memberExpired(now); got != tc.want {
				t.Fatalf("expired = %v, want %v", got, tc.want)
			}
		})
	}
	if !(sessionPlan{}).memberExpired(now) {
		t.Fatal("unknown cache age must start fresh")
	}
	file := filepath.Join(t.TempDir(), "history.jsonl")
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := sessionPlan{file: file, marker: sessionMarker{UpdatedAt: now.Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)}}
	if plan.memberExpired(time.Now()) {
		t.Fatal("recent model history must keep a long-running task warm")
	}
}

func TestMemberCheckpointWithoutLocalHistoryRotatesRemoteID(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	child := &core.Task{ID: "task_remote_child", ParentID: "task_round", ProjectID: "proj_botsteam", Mode: core.ModeDirect}
	first := e.planSessionForWorkspace(ctx, child, emp, true)
	if err := first.writeMarker(sessionMarker{TaskID: child.ID}); err != nil {
		t.Fatal(err)
	}
	first.release()
	warm := e.planSessionForWorkspace(ctx, child, emp, true)
	if warm.id != first.id || warm.marker.TaskID != child.ID || warm.kind != sessionDelegated {
		t.Fatal("remote checkpoint lost its stable history ID")
	}
	warm.release()
	raw, _ := json.Marshal(sessionMarker{TaskID: child.ID, SessionID: first.id, UpdatedAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)})
	if err := os.WriteFile(filepath.Join(first.dir, markerFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := e.planSessionForWorkspace(ctx, child, emp, true)
	defer fresh.release()
	if fresh.kind != sessionFresh || fresh.id == first.id || fresh.marker.TaskID != "" {
		t.Fatal("remote history would still be selected after expiry")
	}
}

func TestLegacyLeaderCheckpointIsNotSubjectToMemberExpiry(t *testing.T) {
	e := &Engine{opts: Options{SessionDir: t.TempDir()}}
	task := &core.Task{ID: "task_legacy_leader", ConversationID: "conv_legacy", Mode: core.ModeLeader}
	emp := &core.Employee{ID: "bot_leader", Role: "leader", ProviderID: "p", ModelID: "m"}
	first := e.planSession(context.Background(), task, emp)
	if err := os.MkdirAll(first.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(first.dir, "legacy.jsonl")
	if err := os.WriteFile(history, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(history, old, old); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sessionMarker{TaskID: task.ID, UpdatedAt: old.UTC().Format(time.RFC3339Nano)})
	if err := os.WriteFile(filepath.Join(first.dir, markerFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	resumed := e.planSession(context.Background(), task, emp)
	if resumed.kind != sessionDelegated || resumed.id != first.id || resumed.file != history {
		t.Fatalf("member rollover broke a legacy Leader resume: %+v", resumed)
	}
}

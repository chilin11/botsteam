package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestDeleteHistoryWaitsForEngineCleanup(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	defer func() {
		e.jobs = map[string]*job{}
		e.activeRuns = map[string]*piruntime.Client{}
		e.compactions = nil
		e.stopping = map[string]bool{}
		e.Close(ctx)
	}()
	a, err := s.CreateConversation(ctx, "proj_botsteam", "A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateConversation(ctx, "proj_botsteam", "B")
	if err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "cleanup-task", ProjectID: "proj_botsteam", ConversationID: a.ID, Title: "done", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
		t.Fatal(err)
	}
	assertBusy := func() {
		t.Helper()
		for _, scope := range []string{a.ID, ""} {
			if err := e.DeleteHistory(ctx, task.ProjectID, scope); !errors.Is(err, store.ErrHistoryBusy) {
				t.Fatalf("scope %q must wait: %v", scope, err)
			}
		}
	}
	e.mu.Lock()
	j := e.newJobLocked(ctx, task)
	e.mu.Unlock()
	assertBusy()
	if err := e.DeleteHistory(ctx, task.ProjectID, b.ID); err != nil {
		t.Fatalf("unrelated conversation: %v", err)
	}
	e.mu.Lock()
	delete(e.jobs, task.ID)
	j.cancel()
	e.activeRuns[task.ID] = &piruntime.Client{}
	e.mu.Unlock()
	assertBusy()
	e.mu.Lock()
	delete(e.activeRuns, task.ID)
	e.compactions = map[string]*chatCompaction{task.ID: {task: task}}
	e.mu.Unlock()
	assertBusy()
	e.mu.Lock()
	delete(e.compactions, task.ID)
	e.stopping[stopKey(task.ProjectID, a.ID)] = true
	e.mu.Unlock()
	assertBusy()
	e.mu.Lock()
	delete(e.stopping, stopKey(task.ProjectID, a.ID))
	e.mu.Unlock()
	if err := e.DeleteHistory(ctx, task.ProjectID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.DeleteHistory(ctx, task.ProjectID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: task.ProjectID, Title: "stale send"}); err == nil {
		t.Fatal("deleted project accepted a stale submission")
	}
}

package engine

import (
	"botsteam/internal/core"
	"context"
	"errors"
	"testing"
	"time"
)

func TestTaskWakeRetryJoinsBeforeChildCleanup(t *testing.T) {
	e, s, parent, leader := planFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failed := &core.Task{ID: "failed", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "failed"}
	if err := s.CreateTask(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, failed.ID, "", core.TaskFailed, core.RunFailed, "execution failed", "", nil); err != nil {
		t.Fatal(err)
	}
	e.setPhase(leader, "waiting_children")
	e.mu.Lock()
	cleanup := e.newJobLocked(ctx, failed)
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.jobs, failed.ID); cleanup.cancel(); e.mu.Unlock() }()
	done := make(chan error, 1)
	go func() { done <- e.waitChildren(ctx, parent.ID) }()
	for {
		e.mu.Lock()
		watching := len(e.taskWaiters[parent.ID]) != 0
		e.mu.Unlock()
		if watching {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	next, err := e.RetryTask(ctx, failed.ID, RetryRequest{})
	if err != nil || next.ParentID != parent.ID {
		t.Fatal(next, err)
	}
	e.mu.Lock()
	delete(e.jobs, failed.ID)
	e.notifyTaskLocked(failed.ID, parent.ID)
	e.mu.Unlock()
	select {
	case err := <-done:
		t.Fatal("resumed before retry finished", err)
	case <-time.After(25 * time.Millisecond):
	}
	if err = e.CancelTask(ctx, next.ID); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !leader.childrenSettled || len(e.taskWaiters[parent.ID]) != 0 {
		t.Fatal("settlement or unsubscribe missing")
	}
}

func TestTaskWakeDependencyUnsubscribes(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	dep := &core.Task{ID: "pending", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "pending"}
	if err := s.CreateTask(ctx, dep); err != nil {
		t.Fatal(err)
	}
	child := *dep
	child.ID = "waiter"
	child.DependencyTaskIDs = []string{dep.ID}
	wait, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if err := e.waitDependencies(wait, &child); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.taskWaiters) != 0 {
		t.Fatal("leaked dependency watcher")
	}
}

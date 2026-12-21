//go:build darwin || linux

package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestExecutionViewDuringRelease(t *testing.T) {
	ctx := t.Context()
	db, m, dir, repo := boundRepo(t)
	b := boundConversation(t, db, m, repo, "release")
	e := NewEngine(db, Options{Worktrees: m})
	t.Cleanup(func() { e.Close(context.Background()) })
	x, err := db.ConversationExecution(ctx, b.ProjectID, b.ConversationID)
	boundOK(t, err)
	target, err := e.ResolveViewTarget(ctx, b.ProjectID, b.ConversationID, x.Ref)
	boundOK(t, err)
	boundOK(t, e.ensureExecution(ctx, target))
	// Pause just the first Git verification after reading the leased row.
	git, err := exec.LookPath("git")
	boundOK(t, err)
	marker, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	script := "#!/bin/sh\nif mkdir '" + marker + "' 2>/dev/null; then while [ ! -e '" + release + "' ]; do sleep 0.01; done; fi\nexec '" + git + "' \"$@\"\n"
	boundOK(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	done := make(chan error, 1)
	go func() {
		got, err := e.ResolveViewTarget(ctx, b.ProjectID, b.ConversationID, x.Ref)
		if err == nil && *got != *target {
			err = errors.New("view changed")
		}
		done <- err
	}()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no verification")
		}
	}
	e.releaseIdleExecution(ctx, b.ID)
	boundOK(t, os.WriteFile(release, nil, 0600))
	boundOK(t, <-done)
	current, err := db.ExecutionBinding(ctx, b.ID)
	boundOK(t, err)
	if current.State != core.BindingRetained || current.LeaseEpoch != target.LeaseEpoch {
		t.Fatal(current)
	}
	boundOK(t, db.SelectExecution(ctx, b.ProjectID, b.ConversationID, core.ExecutionRef{SelectionRevision: x.Ref.SelectionRevision}))
	if _, err = e.ResolveViewTarget(ctx, b.ProjectID, b.ConversationID, x.Ref); !errors.Is(err, store.ErrExecutionSelection) {
		t.Fatal(err)
	}
}
func TestExecutionCompactionAdmission(t *testing.T) {
	ctx := t.Context()
	db, m, _, repo := boundRepo(t)
	b := boundConversation(t, db, m, repo, "compact")
	task := &core.Task{ID: "done", ProjectID: b.ProjectID, ConversationID: b.ConversationID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "completed"}
	boundOK(t, db.CreateTask(ctx, task))
	boundOK(t, db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
	emp, err := db.GetEmployee(ctx, task.AssignedEmployeeID)
	boundOK(t, err)
	emp.ProviderID = core.ACPProviderID
	emp.ModelID = "gemini"
	boundOK(t, db.UpsertEmployee(ctx, emp))
	e := NewEngine(db, Options{Worktrees: m, PrepareRun: func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		t.Fatal("host reached")
		return RunSetup{}, nil
	}})
	t.Cleanup(func() { e.Close(context.Background()) })
	if _, err = e.CompactTask(ctx, task.ID, ""); !errors.Is(err, store.ErrIsolationACP) {
		t.Fatal(err)
	}
	for _, next := range []core.ExecutionBindingState{core.BindingRetained, core.BindingRemoving, core.BindingRemoved} {
		boundOK(t, db.TransitionExecutionBinding(ctx, b, next, ""))
		b.State = next
		b.Revision++
	}
	if _, err = e.CompactTask(ctx, task.ID, ""); !errors.Is(err, store.ErrExecutionClosed) {
		t.Fatal(err)
	}
}

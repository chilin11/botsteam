package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceLocksSerializeSameAndNestedRootsOnly(t *testing.T) {
	e := &Engine{sem: make(chan struct{}, 2), roots: map[string]*rootLease{}, changed: make(chan struct{})}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	release, err := e.acquire(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{project, filepath.Join(project, "nested"), root} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		if unlock, err := e.acquire(ctx, other); !errors.Is(err, context.DeadlineExceeded) {
			if unlock != nil {
				unlock()
			}
			t.Fatalf("overlapping roots ran together: %s %v", other, err)
		}
		cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	independent, err := e.acquire(ctx, filepath.Join(root, "other-project"))
	if err != nil {
		t.Fatal("distinct root blocked", err)
	}
	independent()
	release()
	nested, err := e.acquire(ctx, filepath.Join(project, "nested"))
	if err != nil {
		t.Fatal("released root still blocks", err)
	}
	nested()
}

func TestTeamSiblingsShareLaneButOtherConversationsWait(t *testing.T) {
	e := &Engine{sem: make(chan struct{}, 3), roots: map[string]*rootLease{}, changed: make(chan struct{})}
	root := t.TempDir()
	first, err := e.acquireLane(context.Background(), root, "team:a", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.acquireLane(context.Background(), root, "team:a", nil)
	if err != nil {
		t.Fatal("sibling could not run in parallel", err)
	}
	for _, group := range []string{"", "team:b"} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		if unlock, err := e.acquireLane(ctx, root, group, nil); !errors.Is(err, context.DeadlineExceeded) {
			if unlock != nil {
				unlock()
			}
			t.Fatalf("group %q entered a busy team lane", group)
		}
		cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	if unlock, err := e.acquireLane(ctx, filepath.Join(root, "nested"), "team:a", nil); !errors.Is(err, context.DeadlineExceeded) {
		if unlock != nil {
			unlock()
		}
		t.Fatal("nested root shared a team lane")
	}
	cancel()
	// Lane free but slots exhausted: the waiter reports run_slot_queue once.
	other, _ := e.acquireLane(context.Background(), filepath.Join(t.TempDir(), "x"), "", nil)
	waited := make(chan struct{}, 1)
	done := make(chan func(), 1)
	go func() {
		unlock, _ := e.acquireLane(context.Background(), root, "team:a", func() { waited <- struct{}{} })
		done <- unlock
	}()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("slot wait not reported")
	}
	first()
	(<-done)()
	second()
	other()
	exclusive, err := e.acquireLane(context.Background(), root, "", nil)
	if err != nil {
		t.Fatal("drained lane still busy", err)
	}
	exclusive()
}

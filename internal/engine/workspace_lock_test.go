package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceLocksSerializeSameAndNestedRootsOnly(t *testing.T) {
	e := &Engine{sem: make(chan struct{}, 2), roots: map[string]bool{}, changed: make(chan struct{})}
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

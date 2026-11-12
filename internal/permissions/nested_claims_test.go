package permissions

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNestedProjectsCannotOverwriteAnotherLiveRunsFile(t *testing.T) {
	b := New(time.Second, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parent := Run{RunID: "parent-run", TaskID: "scan-task", ProjectID: "parent", Root: "/workspace"}
	child := Run{RunID: "child-run", TaskID: "coding-task", ProjectID: "child", Root: "/workspace/project"}
	_, cleanupParent := b.Register(ctx, parent)
	defer cleanupParent()
	_, cleanupChild := b.Register(ctx, child)
	defer cleanupChild()
	path := "/workspace/project/code.go"
	if err := b.BeginFile(ctx, child, "write", path); err != nil {
		t.Fatal(err)
	}
	b.Release(child, "write")
	if err := b.BeginFile(ctx, parent, "conflict", path); !errors.Is(err, ErrClaimed) {
		t.Fatalf("different project bypassed global file ownership: %v", err)
	}
	if err := b.BeginFile(ctx, parent, "own-file", "/workspace/report.txt"); err != nil {
		t.Fatalf("unrelated file was blocked: %v", err)
	}
	b.Release(parent, "own-file")
	cleanupChild()
	if err := b.BeginFile(ctx, parent, "after-cleanup", path); err != nil {
		t.Fatalf("completed owner still blocked the file: %v", err)
	}
	b.Release(parent, "after-cleanup")
}

package permissions

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestParallelRunsOwnFilesNotTheWholeProject(t *testing.T) {
	b := New(time.Second, nil)
	ctx := context.Background()
	_, cleanupA := b.Register(ctx, Run{RunID: "ra", TaskID: "ta", ProjectID: "p", EmployeeID: "frontend"})
	_, cleanupB := b.Register(ctx, Run{RunID: "rb", TaskID: "tb", ProjectID: "p", EmployeeID: "backend"})
	defer cleanupB()
	a, bRun := Run{RunID: "ra", TaskID: "ta", ProjectID: "p", EmployeeID: "frontend"}, Run{RunID: "rb", TaskID: "tb", ProjectID: "p", EmployeeID: "backend"}

	if err := b.BeginFile(ctx, a, "a1", "/w/web/app.js"); err != nil {
		t.Fatal(err)
	}
	// A different file proceeds while A's write is still in flight: no project-wide gate.
	if err := b.BeginFile(ctx, bRun, "b1", "/w/api/server.go"); err != nil {
		t.Fatal("parallel member blocked on an unrelated file", err)
	}
	b.Release(a, "a1")
	b.Release(bRun, "b1")
	if err := b.BeginFile(ctx, bRun, "b2", "/w/web/app.js"); !errors.Is(err, ErrClaimed) {
		t.Fatal("teammate overwrote a file owned by a live run", err)
	}
	if err := b.BeginFile(ctx, a, "a2", "/w/web/app.js"); err != nil {
		t.Fatal("owner could not continue editing its own file", err)
	}
	b.Release(a, "a2")
	if got := b.Claims("p"); got["/w/web/app.js"] != "ta" || got["/w/api/server.go"] != "tb" {
		t.Fatalf("claims not visible: %v", got)
	}
	cleanupA()
	if err := b.BeginFile(ctx, bRun, "b3", "/w/web/app.js"); err != nil {
		t.Fatal("claim survived the owning run", err)
	}
	b.Release(bRun, "b3")
}

func TestAbortedWriteDoesNotKeepANewClaim(t *testing.T) {
	b := New(time.Second, nil)
	ctx := context.Background()
	_, cleanupA := b.Register(ctx, Run{RunID: "ra", TaskID: "ta", ProjectID: "p"})
	defer cleanupA()
	_, cleanupB := b.Register(ctx, Run{RunID: "rb", TaskID: "tb", ProjectID: "p"})
	defer cleanupB()
	a, bRun := Run{RunID: "ra", TaskID: "ta", ProjectID: "p"}, Run{RunID: "rb", TaskID: "tb", ProjectID: "p"}
	if err := b.BeginFile(ctx, a, "a1", "/w/x"); err != nil {
		t.Fatal(err)
	}
	b.Abort(a, "a1") // e.g. the user denied this write
	if err := b.BeginFile(ctx, bRun, "b1", "/w/x"); err != nil {
		t.Fatal("denied write still owned the file", err)
	}
	b.Release(bRun, "b1")
}

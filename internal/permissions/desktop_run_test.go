package permissions_test

import (
	"botsteam/internal/permissions"
	"context"
	"testing"
	"time"
)

func TestDesktopRunGrantDiesWithItsRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := permissions.New(time.Second, nil)
	run := permissions.Run{RunID: "one", ProjectID: "project", Root: t.TempDir()}
	_, cleanup := b.Register(ctx, run)
	defer cleanup()
	decide := func(r permissions.Run, cap string, grant bool) {
		t.Helper()
		ch := make(chan error, 1)
		go func() { ch <- b.Ask(ctx, r, cap, "fixture", "fixture") }()
		req := pendingRequest(t, b)
		scope := "once"
		if grant {
			scope = "run"
		}
		if err := b.ResolveScope(req.ID, grant, scope); err != nil {
			t.Fatal(err)
		}
		if err := <-ch; (err == nil) != grant {
			t.Fatalf("unexpected decision: %v", err)
		}
	}
	decide(run, "computer_observe", true)
	if err := b.Ask(ctx, run, "computer_observe", "screen", "test"); err != nil {
		t.Fatal(err)
	}
	decide(run, "computer_control", false)
	other := run
	other.RunID = "two"
	_, done := b.Register(ctx, other)
	defer done()
	decide(other, "computer_observe", false)
	if len(b.Policy(run.ProjectID, run.Root).Capabilities) != 0 {
		t.Fatal("run grant persisted")
	}
	cleanup()
	_, again := b.Register(ctx, run)
	defer again()
	decide(run, "computer_observe", false)
}

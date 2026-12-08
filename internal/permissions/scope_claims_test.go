package permissions

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeclaredOwnedPathsPreClaimAndReadWarning(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	b := New(time.Minute, nil)

	runA := Run{
		RunID:      "run_a",
		TaskID:     "task_a",
		TaskTitle:  "HDR render pipeline",
		ProjectID:  "proj_ps5",
		EmployeeID: "bot_backend_senior",
		Root:       root,
		OwnedPaths: []string{"gui/src/dx12fg.cpp", "gui/src/qml"},
	}
	runB := Run{
		RunID:      "run_b",
		TaskID:     "task_b",
		TaskTitle:  "Config store",
		ProjectID:  "proj_ps5",
		EmployeeID: "bot_backend_senior",
		Root:       root,
		OwnedPaths: []string{"gui/src/configstore.cpp"},
	}
	_, doneA := b.Register(ctx, runA)
	defer doneA()
	_, doneB := b.Register(ctx, runB)
	defer doneB()

	target := filepath.Join(root, "gui", "src", "dx12fg.cpp")
	qmlFile := filepath.Join(root, "gui", "src", "qml", "HudOverlay.qml")

	// Even before runA writes, runB cannot write a file in runA's declared owned_paths.
	err := b.BeginFile(ctx, runB, "c1", target)
	if !errors.Is(err, ErrClaimed) || !strings.Contains(err.Error(), "HDR render pipeline") {
		t.Fatalf("expected ErrClaimed with task title for declared owned_path, got: %v", err)
	}
	if err := b.BeginFile(ctx, runB, "c2", qmlFile); !errors.Is(err, ErrClaimed) {
		t.Fatalf("expected ErrClaimed for directory prefix owned_path, got: %v", err)
	}

	// FileOwner reports declared ownership for concurrent read warnings.
	owner, ok := b.FileOwner(runB, target)
	if !ok || owner.TaskID != "task_a" || owner.TaskTitle != "HDR render pipeline" || !owner.Declared {
		t.Fatalf("unexpected FileOwner for declared scope: ok=%v owner=%+v", ok, owner)
	}
	// Owner reading its own file gets no warning.
	if _, ok := b.FileOwner(runA, target); ok {
		t.Fatal("owner should not receive a concurrent edit warning for its own file")
	}

	// Once runA actually begins editing, FileOwner reports active non-declared ownership.
	if err := b.BeginFile(ctx, runA, "a1", target); err != nil {
		t.Fatalf("owner could not write its own file: %v", err)
	}
	b.Release(runA, "a1")
	owner, ok = b.FileOwner(runB, target)
	if !ok || owner.TaskID != "task_a" || owner.Declared {
		t.Fatalf("expected active claim ownership, got ok=%v owner=%+v", ok, owner)
	}

	// Cleanup releases both claims and declared scopes.
	doneA()
	if _, ok := b.FileOwner(runB, target); ok {
		t.Fatal("ownership leaked after runA cleanup")
	}
	if err := b.BeginFile(ctx, runB, "c3", target); err != nil {
		t.Fatalf("runB should acquire file after runA finished: %v", err)
	}
	b.Release(runB, "c3")
}

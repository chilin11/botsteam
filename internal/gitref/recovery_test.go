package gitref

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoveryRefNoHooksOrIndexChanges(t *testing.T) {
	ctx := t.Context()
	dir := initTestRepo(t)
	state, err := InspectRestore(ctx, dir)
	if err != nil || state.Linked || state.Identity == "" {
		t.Fatal(state, err)
	}
	path := filepath.Join(dir, ".git", "index")
	index, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"reference-transaction", "pre-commit", "post-checkout", "post-index-change"} {
		if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", hook), []byte("#!/bin/sh\ntouch hook-ran\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := CaptureTurnRef(ctx, dir, "turn", "before")
	if err != nil {
		t.Fatal(err)
	}
	if err := ProtectRecovery(ctx, dir, "restore1", tree, tree); err != nil {
		t.Fatal(err)
	}
	if err := ProtectRecovery(ctx, dir, "restore1", tree, tree); err == nil {
		t.Fatal("recovery ref was not create-only")
	}
	if _, err := os.Stat(filepath.Join(dir, "hook-ran")); !os.IsNotExist(err) {
		t.Fatal("hook ran")
	}
	if got, err := InspectRestore(ctx, dir); err != nil || got != state {
		t.Fatal(got, err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, index) {
		t.Fatal("index changed", err)
	}
}

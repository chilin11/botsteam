package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestProjectPermissionsImportAndTransactionalRebind(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stateDir := t.TempDir()
	dsn := filepath.Join(stateDir, "state.db")
	legacy := filepath.Join(stateDir, "permissions.json")
	s, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	oldRoot, nextRoot := t.TempDir(), t.TempDir()
	const project, absorbed = "proj_botsteam", "policy-placeholder"
	if err = s.UpsertProject(ctx, &core.Project{ID: absorbed, Name: "placeholder", RootPath: nextRoot}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]permissions.Policy{
		project:  {ProjectID: project, Root: oldRoot, Capabilities: []string{"shell"}},
		absorbed: {ProjectID: absorbed, Root: nextRoot, Capabilities: []string{"file_write"}},
	})
	if err = os.WriteFile(legacy, raw, 0600); err != nil {
		t.Fatal(err)
	}
	pending := make(chan permissions.Request, 1)
	broker := permissions.New(3*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			pending <- r
		}
	})
	if err = broker.LoadPolicies(legacy, s); err != nil {
		t.Fatal(err)
	}
	if err = broker.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	if got := broker.PolicyState(project, oldRoot); got.InheritsDefault || !slices.Equal(got.Capabilities, []string{"shell"}) {
		t.Fatalf("import: %+v", got)
	}

	rebind := func(root, absorb string, commit bool) int64 {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rev, err := RevokeProjectPermissionsTx(ctx, tx, project, root, absorb)
		if err != nil {
			t.Fatal(err)
		}
		if commit {
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		return rev
	}
	if rev := rebind(nextRoot, absorbed, false); rev != 1 {
		t.Fatalf("rollback epoch %d", rev)
	}
	if got := broker.PolicyState(absorbed, nextRoot); !slices.Equal(got.Capabilities, []string{"file_write"}) {
		t.Fatalf("rollback lost placeholder grant: %+v", got)
	}
	if got := broker.PolicyState(project, oldRoot); !slices.Equal(got.Capabilities, []string{"shell"}) || got.BindingRevision != 0 {
		t.Fatalf("rollback lost original grant: %+v", got)
	}

	run := permissions.Run{RunID: "old-run", ProjectID: project, Root: oldRoot}
	token, cleanup := broker.Register(ctx, run)
	defer cleanup()
	wait := make(chan error, 1)
	go func() { wait <- broker.Ask(ctx, run, "file_write", "fixture", "fixture") }()
	var request permissions.Request
	select {
	case request = <-pending:
	case err := <-wait:
		t.Fatalf("request skipped: %v", err)
	case <-time.After(time.Second):
		t.Fatal("approval not pending")
	}
	if rev := rebind(nextRoot, absorbed, true); rev != 1 {
		t.Fatalf("commit epoch %d", rev)
	}
	if got := broker.PolicyState(project, nextRoot); got.InheritsDefault || len(got.Capabilities) != 0 || got.BindingRevision != 1 {
		t.Fatalf("new explicit []: %+v", got)
	}
	if row, err := s.ProjectPolicy(ctx, absorbed); err != nil || row.Explicit {
		t.Fatalf("placeholder grant not revoked: %+v %v", row, err)
	}
	if _, err := broker.Lookup(token); !errors.Is(err, permissions.ErrInactive) {
		t.Fatalf("old Run lookup = %v", err)
	}
	if err := broker.ResolveScope(request.ID, true, "project"); !errors.Is(err, permissions.ErrInactive) {
		t.Fatalf("old pending approval = %v", err)
	}
	cleanup()
	if err := <-wait; !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("old pending wait = %v", err)
	}

	if rev := rebind(oldRoot, "", true); rev != 2 {
		t.Fatalf("return epoch %d", rev)
	}
	stale := int64(0)
	if err = broker.SetPolicyAt(permissions.Policy{ProjectID: project, Root: oldRoot, Capabilities: []string{"shell"}}, &stale); !errors.Is(err, permissions.ErrPolicyBindingChanged) {
		t.Fatalf("stale same-root update = %v", err)
	}
	if now, err := os.ReadFile(legacy); err != nil || string(now) != string(raw) {
		t.Fatal("SQLite mode rewrote its legacy input", err)
	}
	if err = os.WriteFile(legacy, []byte("invalid stale legacy data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	reopened := permissions.New(time.Second, nil)
	if err = reopened.LoadPolicies(legacy, s); err != nil {
		t.Fatal("legacy re-imported", err)
	}
	if got := reopened.PolicyState(project, oldRoot); got.InheritsDefault || len(got.Capabilities) != 0 || got.BindingRevision != 2 {
		t.Fatalf("restart resurrected old grant: %+v", got)
	}
	if reopened.DefaultPolicy().Mode != "trusted" {
		t.Fatal("default storage was not preserved")
	}
}

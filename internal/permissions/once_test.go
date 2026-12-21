package permissions

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCredentialPathPolicyPriority(t *testing.T) {
	for path, expected := range map[string]PathPolicy{
		"one/.npmrc": PathApprovalOnce, ".netrc": PathApprovalOnce, "two/.PYPIRC": PathApprovalOnce,
		"keys/id_rsa": PathApprovalOnce, "keys/id_ed25519": PathApprovalOnce, "id_ecdsa": PathApprovalOnce, "id_dsa": PathApprovalOnce,
		"key/id_rsa.pub": PathNormal, "notes.txt": PathNormal,
		"one/.ssh/id_rsa": PathDenied, "one/.env.local/.npmrc": PathDenied, "vault.key/id_rsa": PathDenied,
	} {
		if got := ClassifyPath(path); got != expected {
			t.Errorf("%s: %v, want %v", path, got, expected)
		}
	}
}

func TestCredentialOnceCannotInheritOrReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := make(chan Request, 4)
	b := New(2*time.Second, func(r Request) {
		if r.Status == "pending" {
			pending <- r
		}
	})
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	run := Run{RunID: "once-run", ProjectID: "sample", Root: root}
	_, cleanup := b.Register(ctx, run)
	defer cleanup()
	resource := filepath.Join(root, ".npmrc")
	result := make(chan error, 1)
	go func() { result <- b.AskFileOnce(ctx, run, "edit-call", "edit", resource) }()
	var r Request
	select {
	case r = <-pending:
	case err := <-result:
		t.Fatalf("bypassed approval: %v", err)
	case <-time.After(time.Second):
		t.Fatal("approval not requested")
	}
	if r.CallID != "edit-call" || r.Operation != "edit" || r.Resource != resource || !slices.Equal(r.AllowedScopes[:], []string{"once"}) {
		t.Fatalf("bad request %+v", r)
	}
	if err := b.SetPolicy(Policy{ProjectID: run.ProjectID, Root: root, Capabilities: []string{"file_write", "file_read"}}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"project", "run"} {
		if b.ResolveScope(r.ID, true, scope) == nil {
			t.Fatalf("accepted scope %s", scope)
		}
	}
	if err := b.Resolve(r.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := b.BindCredentialEditSnapshot(run, "edit-call", resource, "revision-1"); err != nil {
		t.Fatal(err)
	}
	if err := b.AuthorizeCredentialEdit(ctx, run, "edit-call", resource, "revision-2"); !errors.Is(err, ErrDenied) {
		t.Fatalf("moved snapshot: %v", err)
	}
	if err := b.AuthorizeCredentialEdit(ctx, run, "edit-call", resource, "revision-1"); err != nil {
		t.Fatal(err)
	}
	if err := b.AuthorizeCredentialEdit(ctx, run, "edit-call", resource, "revision-1"); !errors.Is(err, ErrDenied) {
		t.Fatalf("replay: %v", err)
	}
	go func() { result <- b.AskFileOnce(ctx, run, "next-call", "read", resource) }()
	select {
	case r = <-pending:
	case err := <-result:
		t.Fatalf("next call bypassed approval: %v", err)
	case <-time.After(time.Second):
		t.Fatal("next approval not requested")
	}
	if r.CallID != "next-call" || r.Capability != "file_read" {
		t.Fatalf("bad read request: %+v", r)
	}
	if err := b.Resolve(r.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrDenied) {
		t.Fatalf("denial = %v", err)
	}
}

func TestCredentialResourcePolicyLocalAndRootless(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".botsteam", "repo")
	for _, tc := range []struct {
		root, resource string
		want           PathPolicy
	}{
		{root, filepath.Join(root, "main.go"), PathNormal},
		{root, filepath.Join(root, "credentials", "config"), PathDenied},
		{root, filepath.Join(root, ".npmrc", "config"), PathApprovalOnce},
		{root, "credentials/config", PathDenied},
		{"", "credentials/config", PathDenied},
		{"", `C:\credentials\repo\main.go`, PathNormal},
		{"", `C:\repo\.npmrc`, PathApprovalOnce},
		{"", "/home/.botsteam/repo/main.go", PathNormal},
		{"", "/home/repo/.env", PathDenied},
	} {
		if got := fileResourcePolicy(tc.root, tc.resource); got != tc.want {
			t.Errorf("%q: policy=%v want %v", tc.resource, got, tc.want)
		}
	}
}

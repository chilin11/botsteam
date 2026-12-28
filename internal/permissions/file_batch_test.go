package permissions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func registerFileRun(t *testing.T, b *Broker, r Run) Run {
	t.Helper()
	token, stop := b.Register(t.Context(), r)
	t.Cleanup(stop)
	live, err := b.Lookup(token)
	if err != nil {
		t.Fatal(err)
	}
	return live
}

func TestReadConflictsArePrivateScopedAndNonReserving(t *testing.T) {
	b := New(0, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root := t.TempDir()
	reader := registerFileRun(t, b, Run{RunID: "r", ProjectID: "p", Root: root, EmployeeID: "same", OwnedPaths: []string{"mine"}})
	owner := Run{RunID: "w", ProjectID: "p", Root: root, EmployeeID: "same", TaskTitle: "PRIVATE", OwnedPaths: []string{"lib"}}
	_, closeOwner := b.Register(ctx, owner)
	defer closeOwner()
	paths := []string{"mine", "lib/a", "lib/../outside", "lib/.env", "lib2/a", "busy"}
	check := func(scope, busy string) {
		t.Helper()
		got := b.ReadConflicts(reader, paths)
		if got["lib/a"] != scope || got["busy"] != busy {
			t.Fatal(got)
		}
		for name := range got {
			if name != "busy" && name != "lib/a" {
				t.Fatal(got)
			}
		}
	}
	check("teammate_scope", "")
	if len(b.Claims("p")) != 0 {
		t.Fatal("read took a write claim")
	}
	for _, name := range []string{"busy", "lib/a"} {
		if err := b.BeginFile(ctx, owner, name, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	check("teammate_claim", "teammate_claim")
	b.ReleaseFailed(owner, "busy")
	b.Release(owner, "lib/a")
	check("teammate_claim", "")
	for _, run := range []Run{{RunID: "foreign", ProjectID: "q", Root: root}, {RunID: "isolated", ProjectID: "p", Root: t.TempDir()}, {RunID: "readonly", ProjectID: "p", Root: root, ReadOnly: true}, {RunID: "no-files", ProjectID: "p", Root: root, ToolCapabilities: []string{"shell"}}} {
		if got := b.ReadConflicts(registerFileRun(t, b, run), paths); len(got) != 0 {
			t.Fatal(run.RunID, got)
		}
	}
	cancel()
	check("", "")
	closeOwner()
	check("", "")
}

func TestSSHScopesAndOwnership(t *testing.T) {
	b := New(0, nil)
	w := SSHWorkspace{"host", "identity", "/repo"}
	r := Run{RunID: "owner", ProjectID: "p", Root: RemoteRootKey(w.AuthorityID, w.RootIdentity), SSH: w, OwnedPaths: []string{`src\lib`, "one.go"}}
	owner := registerFileRun(t, b, r)
	r.RunID, r.OwnedPaths = "writer", nil
	writer := registerFileRun(t, b, r)
	for _, p := range []string{"/repo/src/lib/a.go", "/repo/one.go"} {
		if err := b.BeginSSHFile(t.Context(), writer, "x", "host", p); !errors.Is(err, ErrClaimed) {
			t.Fatal(p, err)
		}
	}
	for _, p := range []string{"/repo/src/lib2/a.go", "/repo/sub/one.go"} {
		if err := b.BeginSSHFile(t.Context(), writer, "x", "host", p); err != nil {
			t.Fatal(p, err)
		}
		b.Abort(writer, "x")
	}
	for _, p := range []string{"/repo2/a", "/repo/../a", "/repo//a"} {
		if err := b.BeginSSHFile(t.Context(), writer, "x", "host", p); !errors.Is(err, ErrDenied) {
			t.Fatal(p, err)
		}
	}
	if err := b.BeginSSHFile(t.Context(), writer, "x", "wrong", "/repo/a"); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err := b.BeginFiles(t.Context(), writer, []string{"free", "one.go"}); !errors.Is(err, ErrClaimed) || len(b.Claims("p")) != 0 {
		t.Fatal(err)
	}
	batch, err := b.BeginFiles(t.Context(), owner, []string{"one.go"})
	if err != nil {
		t.Fatal(err)
	}
	batch.Release([]string{"one.go"})
	paths := []string{"one.go", "src/lib/a.go"}
	if got := b.ReadConflicts(writer, paths); got["one.go"] != "teammate_claim" || got["src/lib/a.go"] != "teammate_scope" {
		t.Fatal(got)
	}
	if got := b.ReadConflicts(owner, paths); len(got) != 0 {
		t.Fatal(got)
	}
	for _, test := range []struct {
		run  Run
		want Ownership
	}{
		{owner, Ownership{CurrentClaim: true, CurrentDeclared: true}},
		{writer, Ownership{OtherClaim: true, OtherDeclared: true}},
		{registerFileRun(t, b, Run{RunID: "foreign", ProjectID: "other", Root: r.Root, SSH: w}), Ownership{}},
		{registerFileRun(t, b, Run{RunID: "nested", ProjectID: "p", Root: RemoteRootKey("host", "different"), SSH: SSHWorkspace{"host", "different", "/repo"}}), Ownership{}},
	} {
		got, err := b.FileOwnership(test.run, "one.go")
		if test.run.RunID != writer.RunID && len(b.ReadConflicts(test.run, paths)) != 0 {
			t.Fatal("foreign or self warning", test.run.RunID)
		}
		if err != nil || got != test.want {
			t.Fatal(test.run.RunID, got, err)
		}
	}
	r.RunID, r.SSH = "legacy", SSHWorkspace{}
	legacy := registerFileRun(t, b, r)
	if err := b.BeginSSHFile(t.Context(), legacy, "call", "host", "/repo/src/lib/x"); !errors.Is(err, ErrClaimed) {
		t.Fatal(err)
	}
	if _, err := b.BeginFiles(t.Context(), legacy, []string{"x"}); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}

func TestFileBatchRollbackAndPartialCommit(t *testing.T) {
	b := New(0, nil)
	root := t.TempDir()
	r := registerFileRun(t, b, Run{RunID: "r", ProjectID: "p", Root: root})
	other := registerFileRun(t, b, Run{RunID: "other", ProjectID: "p", Root: root})
	batch, err := b.BeginFiles(t.Context(), r, []string{"z", "a"})
	if err != nil {
		t.Fatal(err)
	}
	if batch.CallID("a") == "" || batch.CallID("a") == batch.CallID("z") || batch.items[0].relative != "a" {
		t.Fatal("invalid lease ordering or ids")
	}
	batch.Release([]string{"z"})
	batch.Release(nil)
	if _, err = b.BeginFiles(t.Context(), other, []string{"a", "z"}); !errors.Is(err, ErrClaimed) {
		t.Fatal(err)
	}
	if _, err = b.BeginFiles(t.Context(), r, []string{"z", "a", "a"}); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if len(b.leases) != 0 || len(b.Claims("p")) != 1 {
		t.Fatal("leaked batch")
	}
	got, err := b.FileOwnership(other, "z")
	if err != nil || got != (Ownership{OtherClaim: true}) {
		t.Fatal(got, err)
	}
	if err = b.BeginFile(t.Context(), r, "hold", filepath.Join(root, "z")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := b.BeginFiles(ctx, r, []string{"z", "a"}); done <- err }()
	for {
		b.mu.Lock()
		acquired := len(b.leases) == 2
		b.mu.Unlock()
		if acquired {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("first lease not acquired")
		}
		runtime.Gosched()
	}
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	b.Abort(r, "hold")
	if len(b.leases) != 0 || len(b.claims) != 1 || b.claims[batch.items[1].file.key] != batch.items[1].file || batch.items[1].file.pending != 0 {
		t.Fatal("rollback lost prior claim or leaked reservations")
	}
}

func TestFileBatchOppositeOrder(t *testing.T) {
	b := New(0, nil)
	r := registerFileRun(t, b, Run{RunID: "r", ProjectID: "p", Root: t.TempDir()})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 16)
	for i := 0; i < cap(done); i++ {
		go func() {
			names := []string{"a", "b"}
			if i%2 == 1 {
				names[0], names[1] = names[1], names[0]
			}
			batch, err := b.BeginFiles(ctx, r, names)
			if err == nil {
				runtime.Gosched()
				batch.Release(nil)
			}
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(b.leases) != 0 || len(b.claims) != 0 {
		t.Fatal("batch residue")
	}
}

func TestFileBatchRejectUnsafe(t *testing.T) {
	b := New(0, nil)
	root := t.TempDir()
	r := registerFileRun(t, b, Run{RunID: "r", ProjectID: "p", Root: root})
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	bad := []string{"dir", "../x", "a//x", ".git/config", ".npmrc", ".env", "/outside", "dir/AGENTS.md", `dir\x`}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err == nil {
		bad = append(bad, "link/a")
	}
	for _, p := range bad {
		if _, err := b.BeginFiles(t.Context(), r, []string{"a", p}); !errors.Is(err, ErrDenied) {
			t.Fatal(p, err)
		}
	}
	if len(b.claims) != 0 {
		t.Fatal("unsafe claims")
	}
}

func TestNewFileToolRestrictions(t *testing.T) {
	b := New(0, nil)
	for _, name := range []string{"read_batch", "code_context", "test_impact", "git_inspect", "apply_patch"} {
		if !(Run{ToolCapabilities: []string{"files"}}).AllowsTool(name) || ReviewTool(name) {
			t.Fatal(name)
		}
		pure := name != "apply_patch" && name != "git_inspect"
		if (Run{ReadOnly: true, ToolCapabilities: []string{"files"}}).AllowsTool(name) != pure {
			t.Fatal(name)
		}
		for _, r := range []Run{{WorkspaceMissing: "missing"}, {ReviewOnly: true}, {ToolCapabilities: []string{}}, {ToolCapabilities: []string{"planning", "shell"}}, {sideChat: &sideChatAccess{read: true}}} {
			if r.AllowsTool(name) {
				t.Fatal(name)
			}
		}
	}
	for i, r := range []Run{{ReadOnly: true}, {ReviewOnly: true}, {ToolCapabilities: []string{"shell"}}, {sideChat: &sideChatAccess{read: true}}} {
		r.RunID, r.Root, r.ProjectID = string(rune('a'+i)), t.TempDir(), "p"
		live := registerFileRun(t, b, r)
		live.ReviewOnly, live.ReadOnly, live.ToolCapabilities = false, false, nil
		if _, err := b.BeginFiles(t.Context(), live, []string{"a"}); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
		if _, err := b.FileOwnership(live, "a"); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
}

func TestSSHScopeIsolationAndCleanup(t *testing.T) {
	b := New(0, nil)
	w := SSHWorkspace{"a", "id", `C:\Repo`}
	r := Run{RunID: "owner", ProjectID: "p", Root: RemoteRootKey("a", "id"), SSH: w, OwnedPaths: []string{"src"}}
	_, stop := b.Register(t.Context(), r)
	defer stop()
	r.RunID, r.OwnedPaths = "writer", nil
	writer := registerFileRun(t, b, r)
	if err := b.BeginSSHFile(t.Context(), writer, "call", "a", `c:\REPO\SRC\a`); !errors.Is(err, ErrClaimed) {
		t.Fatal(err)
	}
	for _, other := range []Run{
		{RunID: "project", ProjectID: "p2", Root: r.Root, SSH: w},
		{RunID: "target", ProjectID: "p", Root: RemoteRootKey("b", "id"), SSH: SSHWorkspace{"b", "id", w.CanonicalRoot}},
		{RunID: "root", ProjectID: "p", Root: RemoteRootKey("a", "new"), SSH: SSHWorkspace{"a", "new", w.CanonicalRoot}},
	} {
		batch, err := b.BeginFiles(t.Context(), registerFileRun(t, b, other), []string{"src/a"})
		if err != nil {
			t.Fatal(other.RunID, err)
		}
		batch.Release(nil)
	}
	stop()
	if _, err := b.BeginFiles(t.Context(), writer, []string{"src/a", "SRC/A"}); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	batch, err := b.BeginFiles(t.Context(), writer, []string{"src/a"})
	if err != nil {
		t.Fatal(err)
	}
	batch.Release(nil)
	if len(b.claims) != 0 || len(b.leases) != 0 {
		t.Fatal("SSH claims leaked")
	}
}

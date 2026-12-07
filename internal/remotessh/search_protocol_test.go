//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/search"
)

func TestSearchOverHelperFramesStaysInRoot(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"src", "archive.db"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"src/main.go", "archive.db/example.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package sample\n// TODO here\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "src", ".npmrc"), []byte("TODO remote-credential-sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "sample.go"), []byte("// TODO outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"outside": outside, "alias": "src", "shortcut.go": "src/main.go", ".netrc": "src/.npmrc"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	helper := &helperServer{private: t.TempDir(), ready: true, workspaces: map[string]*FileWorkspace{}}
	t.Cleanup(func() {
		for _, w := range helper.workspaces {
			w.Close()
		}
	})
	client := pipePeers(t, helper.handle)
	ctx := context.Background()
	var ref WorkspaceRef
	if err := client.call(ctx, "", "resolve", struct {
		Path string `json:"path"`
	}{root}, &ref); err != nil {
		t.Fatal(err)
	}
	workspace := &remoteWorkspace{c: &connection{peer: client}, ref: ref}
	for _, start := range []string{"", "src", "src/main.go"} {
		got, err := workspace.Grep(ctx, search.GrepRequest{Pattern: "TODO", Path: start})
		if err != nil || got.FilesSearched != 1 || len(got.Matches) != 1 || got.Matches[0].Path != "src/main.go" || got.Matches[0].Line != 2 {
			t.Fatalf("grep(%q) = %+v, %v", start, got, err)
		}
		found, err := workspace.Find(ctx, search.FindRequest{Pattern: "**/*.go", Path: start})
		if err != nil || len(found.Paths) != 1 || found.Paths[0] != "src/main.go" {
			t.Fatalf("find(%q) = %+v, %v", start, found, err)
		}
	}
	var entries []FileEntry
	if err := workspace.call(ctx, listCredentialSafe, "src", "", "", &entries); err != nil || len(entries) != 1 || entries[0].Name != "main.go" {
		t.Fatalf("credential-safe list = %+v, %v", entries, err)
	}
	if got, err := workspace.Find(ctx, search.FindRequest{Pattern: "**/.npmrc"}); err != nil || len(got.Paths) != 0 {
		t.Fatalf("precise credential glob = %+v, %v", got, err)
	}
	if err := workspace.CheckCredentialPath(ctx, "src/.npmrc", false); err != nil {
		t.Fatal(err)
	}
	if workspace.CheckCredentialPath(ctx, ".netrc", false) == nil {
		t.Fatal("credential metadata check accepted a symlink")
	}
	for _, start := range []string{"alias", "alias/main.go", "shortcut.go", "outside", "archive.db", "archive.db/example.go", "src/.npmrc", "../"} {
		if got, err := workspace.Grep(ctx, search.GrepRequest{Pattern: "TODO", Path: start}); err == nil || len(got.Matches) != 0 {
			t.Errorf("grep(%q) must refuse start, got %+v, %v", start, got, err)
		}
		if got, err := workspace.Find(ctx, search.FindRequest{Pattern: "*.go", Path: start}); err == nil || len(got.Paths) != 0 {
			t.Errorf("find(%q) must refuse start, got %+v, %v", start, got, err)
		}
	}
}

func TestSearchOnAnOlderHelperAsksForReinstall(t *testing.T) {
	client := pipePeers(t, func(_ context.Context, f frame) (json.RawMessage, error) {
		if f.Kind == "grep" || f.Kind == "find" || f.Kind == grepNoFollow || f.Kind == findNoFollow || f.Kind == "list" {
			t.Error("client requested an old frame without credential exclusion")
			return json.RawMessage(`{}`), nil
		}
		return nil, errors.New("helper request kind forbidden")
	})
	workspace := &remoteWorkspace{c: &connection{peer: client}}
	if _, err := workspace.Grep(context.Background(), search.GrepRequest{Pattern: "a"}); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
	if _, err := workspace.Find(context.Background(), search.FindRequest{Pattern: "*.go"}); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
	workspace.run = &ToolRun{}
	if _, err := workspace.List(context.Background(), "."); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("old helper list: %v", err)
	}
	if err := workspace.CheckCredentialPath(context.Background(), ".npmrc", false); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("old helper credential check: %v", err)
	}
}

func TestOpenSearchRootPinsRegisteredDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "original.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := OpenFileWorkspace(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	pinned, err := openSearchRoot(w.ref.CanonicalRoot, w.ref.RootIdentity)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.close()
	if err := os.Rename(dir, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := pinned.ReadDir(".")
	if err != nil || len(entries) != 1 || entries[0].Name() != "original.txt" {
		t.Fatalf("pinned listing = %v, %v", entries, err)
	}
	if _, err := w.Search(context.Background(), "find", search.GrepRequest{Pattern: "*.txt"}); !errors.Is(err, ErrEscape) {
		t.Fatalf("search must reject changed root identity: %v", err)
	}
}

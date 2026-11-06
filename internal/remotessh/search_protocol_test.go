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
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main\n// TODO here\n"), 0o644)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "leak.go"), []byte("// TODO outside\n"), 0o644)
	os.Symlink(outside, filepath.Join(root, "link"))
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	helper := &helperServer{private: private, ready: true, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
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
	got, err := workspace.Grep(ctx, search.GrepRequest{Pattern: "TODO"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Matches) != 1 || got.Matches[0].Path != "src/main.go" || got.Matches[0].Line != 2 {
		t.Fatalf("grep crossed the root or missed: %+v", got.Matches)
	}
	found, err := workspace.Find(ctx, search.FindRequest{Pattern: "**/*.go"})
	if err != nil || len(found.Paths) != 1 || found.Paths[0] != "src/main.go" {
		t.Fatalf("find = %+v, %v", found, err)
	}
	if _, err := workspace.Grep(ctx, search.GrepRequest{Pattern: "x", Path: "../"}); err == nil {
		t.Fatal("escaping start path accepted")
	}
}

func TestSearchOnAnOlderHelperAsksForReinstall(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) {
		return nil, errors.New("helper request kind forbidden")
	})
	workspace := &remoteWorkspace{c: &connection{peer: client}}
	if _, err := workspace.Grep(context.Background(), search.GrepRequest{Pattern: "a"}); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
}

package search

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func fixture() fstest.MapFS {
	return fstest.MapFS{
		"main.go":                   {Data: []byte("package main\n\nfunc main() {\n\tprintln(\"Hello\")\n}\n")},
		"src/app.ts":                {Data: []byte("export const hello = 1\n")},
		"src/view.tsx":              {Data: []byte("// hello view\n")},
		"src/deep/x/util.ts":        {Data: []byte("const HELLO = 2\n")},
		"node_modules/lib/index.js": {Data: []byte("hello from dependency\n")},
		".git/config":               {Data: []byte("hello git\n")},
		".env":                      {Data: []byte("SECRET=hello\n")},
		"bin/tool":                  {Data: []byte("hello\x00binary")},
		"big.txt":                   {Data: []byte(strings.Repeat("a", MaxFileBytes+1))},
	}
}

func hideEnv(rel string, _ bool) bool { return strings.HasPrefix(filepath.Base(rel), ".env") }

func TestGrepSkipsNoiseHiddenBinaryAndLargeFiles(t *testing.T) {
	out, err := Grep(context.Background(), fixture(), GrepRequest{Pattern: "hello", IgnoreCase: true}, hideEnv)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, m := range out.Matches {
		paths = append(paths, m.Path)
	}
	if got := strings.Join(paths, ","); got != "main.go,src/app.ts,src/deep/x/util.ts,src/view.tsx" {
		t.Fatalf("matches = %s", got)
	}
	if out.SkippedFiles != 2 || out.Truncated {
		t.Fatalf("skipped=%d truncated=%v", out.SkippedFiles, out.Truncated)
	}
	// An explicit noise directory is searched when it is the start path.
	dep, err := Grep(context.Background(), fixture(), GrepRequest{Pattern: "dependency", Path: "node_modules"}, nil)
	if err != nil || len(dep.Matches) != 1 {
		t.Fatalf("explicit node_modules: %v %+v", err, dep)
	}
}

func TestGrepContextLimitLiteralAndGlob(t *testing.T) {
	out, err := Grep(context.Background(), fixture(), GrepRequest{Pattern: "println(", Literal: true, Context: 1}, nil)
	if err != nil || len(out.Matches) != 1 {
		t.Fatalf("%v %+v", err, out)
	}
	m := out.Matches[0]
	if m.Line != 4 || len(m.Before) != 1 || len(m.After) != 1 || m.After[0] != "}" {
		t.Fatalf("context = %+v", m)
	}
	limited, _ := Grep(context.Background(), fixture(), GrepRequest{Pattern: "(?i)hello", Limit: 1}, nil)
	if len(limited.Matches) != 1 || !limited.Truncated {
		t.Fatalf("limit = %+v", limited)
	}
	tsx, _ := Grep(context.Background(), fixture(), GrepRequest{Pattern: "hello", Glob: "*.tsx"}, nil)
	if len(tsx.Matches) != 1 || tsx.Matches[0].Path != "src/view.tsx" {
		t.Fatalf("glob = %+v", tsx)
	}
}

func TestInvalidInputIsRejected(t *testing.T) {
	for _, req := range []GrepRequest{{Pattern: ""}, {Pattern: "("}, {Pattern: "x", Path: "../etc"}, {Pattern: "x", Path: "/etc"}, {Pattern: "x", Path: "missing"}} {
		if _, err := Grep(context.Background(), fixture(), req, nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: err = %v", req, err)
		}
	}
	if _, err := Find(context.Background(), fixture(), FindRequest{Pattern: "a//b"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad glob accepted: %v", err)
	}
}

func TestIndexAndFindHaveIndependentLimits(t *testing.T) {
	files := fstest.MapFS{}
	for i := range 4100 {
		files[fmt.Sprintf("%04d.go", i)] = &fstest.MapFile{}
	}
	find, err := Find(t.Context(), files, FindRequest{Pattern: "*", Limit: 5000}, nil)
	if err != nil || len(find.Paths) != MaxPaths || !find.Truncated {
		t.Fatalf("find: %d %v %v", len(find.Paths), find.Truncated, err)
	}
	index, err := IndexPaths(t.Context(), files, nil)
	if err != nil || len(index.Paths) != 4096 || !index.Truncated {
		t.Fatalf("index: %d %v %v", len(index.Paths), index.Truncated, err)
	}
}

func TestScanPathsEarlyStopJoinsReaders(t *testing.T) {
	started, done := make(chan struct{}), make(chan struct{})
	scan := func(ctx context.Context, p string) string {
		if p == "first" {
			<-started
		} else {
			close(started)
			<-ctx.Done()
			close(done)
		}
		return p
	}
	for p := range ScanPaths(t.Context(), []string{"first", "second"}, scan) {
		if p != "first" {
			t.Fatal(p)
		}
		break
	}
	select {
	case <-done:
	default:
		t.Fatal("reader outlived scan")
	}
}

func TestGlobForms(t *testing.T) {
	cases := map[string]map[string]bool{
		"*.ts":          {"src/app.ts": true, "a.ts": true, "src/view.tsx": false},
		"src/*.ts":      {"src/app.ts": true, "src/deep/x/util.ts": false},
		"src/**/*.ts":   {"src/app.ts": true, "src/deep/x/util.ts": true, "main.ts": false},
		"**/*.{ts,tsx}": {"src/view.tsx": true, "src/app.ts": true, "main.go": false},
		"src/deep/**":   {"src/deep/x/util.ts": true, "src/app.ts": false},
	}
	for pattern, want := range cases {
		g, err := CompileGlob(pattern)
		if err != nil {
			t.Fatal(pattern, err)
		}
		for rel, ok := range want {
			if g.Match(rel) != ok {
				t.Errorf("%s ~ %s = %v", pattern, rel, !ok)
			}
		}
	}
}

func TestFindAndListOnRealRootDoNotFollowLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "pkg", "a.go"), []byte("package pkg\n"), 0o644)
	os.WriteFile(filepath.Join(outside, "leak.go"), []byte("package leak\n"), 0o644)
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	found, err := Find(context.Background(), root.FS(), FindRequest{Pattern: "*.go"}, nil)
	if err != nil || strings.Join(found.Paths, ",") != "pkg/a.go" {
		t.Fatalf("find = %v %+v", err, found)
	}
	listed, err := List(context.Background(), root.FS(), "", nil)
	if err != nil || len(listed.Entries) != 2 || listed.Entries[0].Type != "link" || listed.Entries[1].Type != "dir" {
		t.Fatalf("list = %v %+v", err, listed)
	}
}

package search

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type checkedFS struct {
	fs.FS
	t *testing.T
}

func (f checkedFS) Open(name string) (fs.File, error) {
	if name == "build" || strings.HasPrefix(name, "build/") || name == "link/.gitignore" {
		f.t.Errorf("opened excluded path %q", name)
	}
	return f.FS.Open(name)
}

func TestGitIgnoreWalk(t *testing.T) {
	t.Setenv("PATH", "")
	files := fstest.MapFS{
		".git/config":     {},
		".gitignore":      {Data: []byte("# outputs\r\nbuild/\r\n/src/**/gen*.go\n*.tmp.go\n!src/keep.tmp.go\n")},
		"src/.gitignore":  {Data: []byte("local.go\n")},
		"link/.gitignore": {Mode: fs.ModeSymlink, Data: []byte("../.gitignore")},
	}
	for _, name := range []string{"build/out.go", "node_modules/lib.go", "src/local.go", "src/gen.go", "src/deep/gen2.go", "src/deep/drop.tmp.go", "src/keep.tmp.go", "src/-new file\n1.go", "other/local.go", "z/local.go"} {
		files[name] = &fstest.MapFile{Data: []byte("needle")}
	}
	root := checkedFS{files, t}
	for _, tc := range []struct {
		start string
		want  []string
	}{
		{"", []string{"other/local.go", "src/-new file\n1.go", "src/keep.tmp.go", "z/local.go"}},
		{"src", []string{"src/-new file\n1.go", "src/keep.tmp.go"}},
		{"src/deep", nil}, {"src/gen.go", nil},
	} {
		found, err := Find(t.Context(), root, FindRequest{Pattern: "*.go", Path: tc.start}, nil)
		if err != nil || found.Truncated || !slices.Equal(found.Paths, tc.want) {
			t.Fatalf("find %q: %+v %v", tc.start, found, err)
		}
		got, err := Grep(t.Context(), root, GrepRequest{Pattern: "needle", Glob: "*.go", Path: tc.start}, nil)
		if err != nil || got.FilesSearched != len(tc.want) || len(got.Matches) != len(tc.want) {
			t.Fatalf("grep %q: %+v %v", tc.start, got, err)
		}
		for i, m := range got.Matches {
			if m.Path != tc.want[i] {
				t.Fatalf("grep %q: %+v", tc.start, got)
			}
		}
	}
}

func TestNonGitWalk(t *testing.T) {
	files := fstest.MapFS{".gitignore": {Data: []byte("build/\n")}, "build/x.go": {Data: []byte("hello")}, "node_modules/x.go": {}}
	got, err := Find(t.Context(), files, FindRequest{Pattern: "*.go"}, nil)
	if err != nil || !slices.Equal(got.Paths, []string{"build/x.go"}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestOrderedParallelScan(t *testing.T) {
	files := fstest.MapFS{"a/x": {Data: []byte("hit\nhit")}, "a.txt": {Data: []byte(strings.Repeat("x", 80000) + "\nhit\n\nhit")}, "b": {Data: []byte{0}}, "c": {Data: []byte("hit")}, "d": {Data: []byte("hit")}, "e": {Data: []byte("hit")}}
	found, err := Find(t.Context(), files, FindRequest{Pattern: "*", Limit: 1}, nil)
	if err != nil || !found.Truncated || !slices.Equal(found.Paths, []string{"a.txt"}) {
		t.Fatalf("%+v %v", found, err)
	}
	var baseline string
	for range 20 {
		got, err := Grep(t.Context(), files, GrepRequest{Pattern: "hit", Limit: 5}, nil)
		if err != nil || !got.Truncated || got.FilesSearched != 4 || got.SkippedFiles != 1 || len(got.Matches) != 5 {
			t.Fatalf("%+v %v", got, err)
		}
		for i, name := range []string{"a.txt", "a.txt", "a/x", "a/x", "c"} {
			if m := got.Matches[i]; m.Path != name || m.Line != []int{2, 4, 1, 2, 1}[i] {
				t.Fatalf("order: %+v", got)
			}
		}
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if baseline != "" && string(data) != baseline {
			t.Fatalf("changed output %s", data)
		}
		baseline = string(data)
	}
}

func TestScanBudgetAndCancellation(t *testing.T) {
	files := fstest.MapFS{"x": {Data: []byte(strings.Repeat(strings.Repeat("a", 300)+"\n", 400))}}
	got, err := Grep(t.Context(), files, GrepRequest{Pattern: "a", Limit: MaxMatches}, nil)
	if err != nil || !got.Truncated || len(got.Matches) != MaxOutputBytes/(300+1+16) {
		t.Fatalf("matches=%d truncated=%v err=%v", len(got.Matches), got.Truncated, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Grep(ctx, files, GrepRequest{Pattern: "a"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

type gatedFS struct {
	fs.FS
	ctx     context.Context
	opened  chan string
	release chan struct{}
}

func (f gatedFS) Open(name string) (fs.File, error) {
	if name != "." {
		select {
		case f.opened <- name:
		case <-f.ctx.Done():
			return nil, f.ctx.Err()
		}
		select {
		case <-f.release:
		case <-f.ctx.Done():
			return nil, f.ctx.Err()
		}
	}
	return f.FS.Open(name)
}

func TestParallelReadsJoinOnCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	files := fstest.MapFS{"a": {}, "b": {}, "c": {}, "d": {}, "e": {}}
	root := gatedFS{files, ctx, make(chan string), make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := Grep(ctx, root, GrepRequest{Pattern: "hit"}, nil); done <- err }()
	for range 4 {
		select {
		case <-root.opened:
		case <-ctx.Done():
			t.Fatal("workers did not overlap")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("search did not stop")
	}
}

// Trigger cancellation at the merge's first parent-context check after the
// worker opens the file, without depending on the scheduler's select order.
type cancelAtMerge struct {
	context.Context
	cancel context.CancelFunc
	opened <-chan string
}

func (c cancelAtMerge) Err() error {
	select {
	case <-c.opened:
		c.cancel()
	default:
	}
	return c.Context.Err()
}

func TestGrepTruncationPrefersCancellation(t *testing.T) {
	for _, limit := range []int{1, MaxMatches} {
		ctx, cancel := context.WithCancel(t.Context())
		opened := make(chan string, 1)
		release := make(chan struct{})
		close(release)
		files := fstest.MapFS{"x": {Data: []byte(strings.Repeat(strings.Repeat("a", 300)+"\n", 400))}}
		root := gatedFS{files, ctx, opened, release}
		got, err := Grep(cancelAtMerge{ctx, cancel, opened}, root, GrepRequest{Pattern: "a", Limit: limit}, nil)
		cancel()
		if !got.Truncated || !errors.Is(err, context.Canceled) {
			t.Fatalf("limit=%d truncated=%v err=%v", limit, got.Truncated, err)
		}
	}
}

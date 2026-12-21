package search

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRepoMapSymbolsBudgetAndInvalidation(t *testing.T) {
	root := t.TempDir()
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	write := func(name, data string) {
		t.Helper()
		if err := dir.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := dir.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(start string) MapResult {
		t.Helper()
		out, err := RepoMap(t.Context(), dir, MapScope{"p", root, 1}, start, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	read := func() string { return strings.Join(scan(".").Entries, "\n") }
	write(".git/config", "")
	write(".gitignore", "excluded/\n")
	write("excluded/x.go", "package secret")
	write("node_modules/x.go", "package secret")
	write("src/other.js", "secret")
	src := "package pkg\n//line secret:99\ntype Visible struct{ secret string }\nfunc (v Visible) Hello(a string) int {println(\"secret\");return 0}\nfunc hidden(){}\nconst Secret=\"secret\"\nfunc Generic[T any](v T) T {return v}\n"
	write("src/a.go", src)
	got := read()
	for _, s := range []string{"1 package pkg", "3 type Visible", "4 func (v Visible) Hello(a string) int", "7 func Generic[T any](v T) T", "src/other.js"} {
		if !strings.Contains(got, s) {
			t.Fatalf("missing %s: %s", s, got)
		}
	}
	for _, s := range []string{"secret", "hidden", "Secret", "excluded", "node_modules", "println"} {
		if strings.Contains(got, s) {
			t.Fatal(got)
		}
	}
	if len(scan("excluded/x.go").Entries) != 0 {
		t.Fatal("ignore bypass")
	}
	before, err := dir.Stat("src/a.go")
	if err != nil {
		t.Fatal(err)
	}
	write("src/a.go", strings.Replace(src, "Hello", "World", 1))
	if err := dir.Chtimes("src/a.go", before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "Hello") || !strings.Contains(got, "World") {
		t.Fatal(got)
	}
	write(".gitignore", "src/\nexcluded/\n")
	if got := read(); strings.Contains(got, "World") {
		t.Fatal(got)
	}
	write(".gitignore", "excluded/\n")
	if err := dir.Remove("src/a.go"); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "World") {
		t.Fatal(got)
	}
	if err := dir.Symlink("../excluded/x.go", "src/a.go"); err == nil && strings.Contains(read(), "src/a.go") {
		t.Fatal("link exposed")
	}
	var b strings.Builder
	b.WriteString("package pkg\n")
	for i := range 300 {
		fmt.Fprintf(&b, "func Export中%d(){}\n", i)
	}
	write("src/b.go", b.String())
	out := scan("src")
	raw, _ := json.Marshal(out)
	wire, _ := json.Marshal(string(raw))
	if !out.Truncated || len(wire)+1 > 1500 || len(wire) < 1000 {
		t.Fatalf("%d: %s", len(wire), raw)
	}
	again, _ := json.Marshal(scan("src"))
	if string(raw) != string(again) {
		t.Fatal("not deterministic")
	}
}

func TestRepoMapAncestorReplacementAndConcurrentCache(t *testing.T) {
	root := t.TempDir()
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := dir.Mkdir("src", 0700); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile("src/file.go", []byte("package example\nfunc Safe(t struct{ X string `json:\"never\"` }){}\nfunc Size(a [len(\"never\")]int){}"), 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			out, e := RepoMap(t.Context(), dir, MapScope{Project: "p", Root: root, Revision: int64(i % 2)}, "src", nil)
			if e != nil || len(out.Entries) != 1 || strings.Contains(out.Entries[0], "never") || !strings.Contains(out.Entries[0], "func Safe") {
				t.Errorf("%v %v", out, e)
			}
		})
	}
	wg.Wait()
	walk := mapWalk{ctx: t.Context(), root: dir, dirs: map[string]os.FileInfo{}, remaining: mapEntries, bytes: mapBytes}
	if paths := walk.paths(".", nil); len(paths) != 1 {
		t.Fatal(paths)
	}
	if err := dir.Rename("src", "other"); err != nil {
		t.Fatal(err)
	}
	if err := dir.Symlink("other", "src"); err != nil {
		t.Skip(err)
	}
	if f, e := walk.open("src/file.go"); e == nil {
		f.Close()
		t.Fatal("followed swapped parent")
	}
}

package codequery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestScopeAndDefaults(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{"go.mod": "module demo.test/m\n", "p.go": "package p\n"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(op, raw string) plan {
		t.Helper()
		p, e := prepare(root, Request{op, json.RawMessage(raw)})
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := check("go_symbol_references", `{"file":"p.go","symbol":"T.Field"}`)
	if !slices.Equal(p.argv, []string{"mcp"}) || p.args["file"] != filepath.Join(root, "p.go") {
		t.Fatal(p)
	}
	check("go_package_api", `{"packagePaths":["demo.test/m"]}`)
	p = check("find_symbol", `{"name_path_pattern":"/T/Field","relative_path":"p.go"}`)
	if p.args["max_answer_chars"] != maxText || p.args["max_matches"] != 32 || !slices.Contains(p.argv, root) {
		t.Fatal(p)
	}
	for _, op := range []string{"find_code", "find_code_by_rule"} {
		raw := `{"pattern":"x"}`
		if op == "find_code_by_rule" {
			raw = `{"yaml":"rule: {}"}`
		}
		p = check(op, raw)
		if p.name != "ast-grep-server" || len(p.argv) != 0 || p.args["project_folder"] != root || p.args["max_results"] != 32 {
			t.Fatal(p)
		}
	}
}

func TestDescendantSearchPathAndRoot(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(root, "program")
	if e := os.WriteFile(target, []byte("not run"), 0700); e != nil {
		t.Fatal(e)
	}
	bin, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, filepath.Join(bin, "go")); e != nil {
		t.Skipf("symlink unavailable: %v", e)
	}
	t.Setenv("PATH", bin)
	if slices.Contains(searchDirs(root), bin) {
		t.Fatal("descendant PATH includes directory linking back to project")
	}
	link := filepath.Join(t.TempDir(), "project")
	if e := os.Symlink(root, link); e != nil {
		t.Fatal(e)
	}
	if _, e := Run(context.Background(), link, query("x")); e == nil {
		t.Fatal("symlink root accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Run(ctx, root, query("x")); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

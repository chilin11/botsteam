package codequery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Offline opt-in smoke. Put the installed gopls, serena, ast-grep-server,
// ast-grep, and Serena's language dependencies on PATH; prewarm uv's pyright
// cache and set UV_CACHE_DIR if nonstandard. No installer is run by this test.
func TestReal(t *testing.T) {
	if os.Getenv("BOTSTEAM_CODEQUERY_SMOKE") != "1" {
		t.Skip("opt in with BOTSTEAM_CODEQUERY_SMOKE=1 and provisioned code tools")
	}
	g, p := t.TempDir(), t.TempDir()
	write := func(root, name, text string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(g, "go.mod", "module fixture.example/query\n\ngo 1.23\n")
	write(g, "fixture.go", "package fixture\nfunc QueryMarker() int { return 1 }\nfunc QueryCaller() int { return QueryMarker() }\n")
	write(p, "sample.py", "def marker():\n    return 1\n\ndef caller():\n    return marker()\n")
	// Private project metadata/cwd must win over project-controlled tool config.
	if err := os.Mkdir(filepath.Join(p, ".serena"), 0700); err != nil {
		t.Fatal(err)
	}
	write(p, ".serena/project.yml", "intentionally invalid: [")
	write(p, "sgconfig.yml", "intentionally invalid: [")
	for _, tc := range []struct{ root, op, params, want string }{
		{g, "go_symbol_references", `{"file":"fixture.go","symbol":"QueryMarker"}`, "func QueryCaller"},
		{g, "go_search", `{"query":"QueryMarker"}`, "QueryMarker"},
		{g, "go_package_api", `{"packagePaths":["fixture.example/query"]}`, "QueryMarker"},
		{p, "find_symbol", `{"relative_path":"sample.py","name_path_pattern":"marker"}`, "marker"},
		{p, "find_referencing_symbols", `{"relative_path":"sample.py","name_path":"marker"}`, "caller"},
		{p, "get_symbols_overview", `{"relative_path":"sample.py"}`, "caller"},
		{p, "find_code", `{"language":"python","pattern":"return $F()"}`, "return marker()"},
		{p, "find_code_by_rule", `{"yaml":"id: calls\nlanguage: Python\nrule:\n  pattern: return $F()"}`, "return marker()"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			r, e := Run(context.Background(), tc.root, Request{tc.op, json.RawMessage(tc.params)})
			if e != nil || !strings.Contains(r.Text, tc.want) {
				t.Fatalf("expected %q; got %+v (%v)", tc.want, r, e)
			}
		})
	}
}

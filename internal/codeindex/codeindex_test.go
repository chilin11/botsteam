package codeindex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func fixtureWorkspace(t *testing.T) (string, *os.Root, Workspace) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.24\n",
		"pkg/core/calc.go": `package core

// Engine runs calculations.
type Engine struct{}

func (e *Engine) Compute(x int) int {
	return helper(x)
}

func helper(x int) int {
	return x + 1
}

type Runner interface {
	Run()
}
`,
		"pkg/core/calc_test.go": `package core

import "testing"

func TestCompute(t *testing.T) {
	var e Engine
	if e.Compute(1) != 2 {
		t.Fatal("bad")
	}
}
`,
		"pkg/app/main.go": `package app

import "example.com/demo/pkg/core"

func Execute() int {
	var e core.Engine
	return e.Compute(41)
}
`,
		"pkg/app/main_test.go": `package app

import "testing"

func TestExecute(t *testing.T) {
	if Execute() != 42 {
		t.Fatal("bad")
	}
}
`,
		"pkg/other/dup.go": `package other

func helper(x int) int { return x * 2 }
`,
		"web/widget.js": `import { format } from './util.js';

export function renderWidget(v) {
  return format(v);
}
`,
		"scripts/widget.test.cjs": `const assert = require('assert');
const { renderWidget } = require('../web/widget.js');
assert.ok(renderWidget);
`,
		"android/app/src/main/java/Main.java":     "class Main {}\n",
		"android/app/src/test/java/MainTest.java": "class MainTest {}\n",
		".env": "SECRET_KEY=supersecret\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Add a symlink pointing outside the root to verify no-follow enforcement.
	outside := filepath.Join(t.TempDir(), "outside.go")
	_ = os.WriteFile(outside, []byte("package outside\nfunc Leak() {}\n"), 0o644)
	_ = os.Symlink(outside, filepath.Join(dir, "pkg", "core", "link.go"))

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	ws := Workspace{FS: RootFS(root), Identity: "ws-1", PermissionScope: "read-only"}
	return dir, root, ws
}

func TestReadSymbolsExactAmbiguousAndCallers(t *testing.T) {
	_, _, ws := fixtureWorkspace(t)
	var idx Index

	// Qualified method with callers and callees.
	res, err := idx.ReadSymbols(context.Background(), ws, SymbolRequest{
		File:           "pkg/core/calc.go",
		Symbols:        []string{"(*Engine).Compute", "Runner"},
		IncludeCallers: true,
		IncludeCallees: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Symbols) != 2 {
		t.Fatalf("got %d symbols", len(res.Symbols))
	}
	comp := res.Symbols[0]
	if comp.Name != "Engine.Compute" || comp.Kind != "method" || comp.Source != "go_ast" || comp.Confidence != "high" {
		t.Fatalf("unexpected symbol: %+v", comp)
	}
	if comp.CalleesState != "available" || !slices.Contains(comp.Callees, "helper") {
		t.Fatalf("missing callees: %+v", comp)
	}
	if len(comp.Callers) == 0 || !slices.ContainsFunc(comp.Callers, func(r SymbolReference) bool {
		return r.Path == "pkg/app/main.go" && r.Kind == "call"
	}) {
		t.Fatalf("expected direct call from pkg/app/main.go, got %+v", comp.Callers)
	}
	// Interface has no body -> callees must be marked unavailable, not fabricated.
	if res.Symbols[1].CalleesState != "unavailable" {
		t.Fatalf("expected unavailable callees for interface, got %+v", res.Symbols[1])
	}

	// Ambiguous short symbol across repo returns candidates without silently choosing.
	amb, err := idx.ReadSymbols(context.Background(), ws, SymbolRequest{
		Symbols: []string{"helper"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(amb.Symbols) != 1 || !amb.Symbols[0].Ambiguous || len(amb.Symbols[0].Candidates) != 2 {
		t.Fatalf("expected ambiguous candidates, got %+v", amb.Symbols)
	}

	// JS symbol reading works.
	jsRes, err := idx.ReadSymbols(context.Background(), ws, SymbolRequest{
		File:           "web/widget.js",
		Symbols:        []string{"renderWidget"},
		IncludeCallees: true,
	})
	if err != nil || len(jsRes.Symbols) != 1 || jsRes.Symbols[0].Name != "renderWidget" || !slices.Contains(jsRes.Symbols[0].Callees, "format") {
		t.Fatalf("unexpected JS symbol result: err=%v res=%+v", err, jsRes)
	}
}

func TestBuildContextRankingBudgetAndSecurity(t *testing.T) {
	_, _, ws := fixtureWorkspace(t)
	var idx Index

	res, err := idx.BuildContext(context.Background(), ws, ContextRequest{
		Query:        "Compute",
		BudgetTokens: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Estimate || res.BudgetUsed <= 0 || res.BudgetUsed > 2000 || len(res.Sections) == 0 {
		t.Fatalf("unexpected context response: %+v", res)
	}
	if res.Sections[0].Kind != "definitions" || res.Sections[0].Items[0].Path != "pkg/core/calc.go" {
		t.Fatalf("expected definition ranked first, got %+v", res.Sections[0])
	}
	// Ensure symlinked outside file and .env never appear.
	for _, sec := range res.Sections {
		for _, item := range sec.Items {
			if strings.Contains(item.Path, "link.go") || strings.Contains(item.Path, ".env") || strings.Contains(item.Snippet, "supersecret") {
				t.Fatalf("security leak in context: %+v", item)
			}
		}
	}

	// Custom tokenizer disables Estimate flag.
	exact, err := idx.BuildContext(context.Background(), ws, ContextRequest{
		Query:        "Compute",
		BudgetTokens: 512,
		TokenCounter: func(s string) int { return len(s) / 4 },
	})
	if err != nil || exact.Estimate {
		t.Fatalf("expected Estimate=false with custom tokenizer: err=%v res=%+v", err, exact)
	}

	// Reject hidden/escape paths.
	if _, err := idx.ReadSymbols(context.Background(), ws, SymbolRequest{File: ".env", Symbols: []string{"SECRET_KEY"}}); err == nil {
		t.Fatal("accepted hidden .env file")
	}
	if _, err := idx.ReadSymbols(context.Background(), ws, SymbolRequest{File: "../outside.go", Symbols: []string{"Leak"}}); err == nil {
		t.Fatal("accepted path traversal")
	}
}

func TestJSDestructuredSignatureAndDirectImpact(t *testing.T) {
	dir, _, ws := fixtureWorkspace(t)
	source := "function gracefulQuit({ app, canQuit = async () => { return true; } },\n { stop } = {}) {\n" +
		"  const label = `}`; /* } */ const re = /[}]/; // }\n" +
		"  if (canQuit()) { stop(); }\n  return { app };\n}\nfunction next() {}"
	for name, content := range map[string]string{"web/lifecycle.cjs": source, "web/lifecycle.test.cjs": "const { gracefulQuit } = require('./lifecycle.cjs');\ngracefulQuit({});", "unrelated.bin": "\x00"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var idx Index
	res, err := idx.ReadSymbols(t.Context(), ws, SymbolRequest{File: "web/lifecycle.cjs", Symbols: []string{"gracefulQuit"}, IncludeCallers: true, IncludeCallees: true})
	if err != nil || len(res.Symbols) != 1 {
		t.Fatalf("lookup: %v %+v", err, res)
	}
	s := res.Symbols[0]
	if s.EndLine != 6 || s.Body != strings.Split(source, "\nfunction next")[0] || !slices.Contains(s.Callees, "stop") || len(s.Callers) == 0 {
		t.Fatalf("bad JS record: %+v", s)
	}
	for _, caller := range s.Callers {
		if caller.Path == s.Path && caller.Line == 1 {
			t.Fatal("declaration classified as a caller")
		}
	}
	impact, err := idx.TestImpact(t.Context(), ws, ImpactRequest{Files: []string{s.Path}, Symbols: []string{"gracefulQuit"}, Scope: "direct"})
	if err != nil || impact.Incomplete || !slices.Equal(impact.DirectTests, []string{"web/lifecycle.test.cjs"}) {
		t.Fatalf("impact: %v %+v", err, impact)
	}
}

func TestImpactGoJSGradleAndUnmapped(t *testing.T) {
	_, _, ws := fixtureWorkspace(t)
	var idx Index

	goRes, err := idx.TestImpact(context.Background(), ws, ImpactRequest{
		Files: []string{"pkg/core/calc.go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(goRes.DirectTests, "pkg/core/calc_test.go") || !slices.Contains(goRes.DirectTests, "pkg/app/main_test.go") {
		t.Fatalf("expected same-pkg and reverse-import tests, got %+v", goRes)
	}
	if len(goRes.SuggestedChecks) == 0 || goRes.SuggestedChecks[0].Argv[0] != "go" {
		t.Fatalf("expected go test check, got %+v", goRes.SuggestedChecks)
	}

	jsRes, err := idx.TestImpact(context.Background(), ws, ImpactRequest{
		Files: []string{"web/widget.js"},
	})
	if err != nil || !slices.Contains(jsRes.DirectTests, "scripts/widget.test.cjs") {
		t.Fatalf("expected JS test match, err=%v res=%+v", err, jsRes)
	}

	androidRes, err := idx.TestImpact(context.Background(), ws, ImpactRequest{
		Files: []string{"android/app/src/main/java/Main.java"},
	})
	if err != nil || !slices.Contains(androidRes.AffectedModules, "android") || !slices.Contains(androidRes.DirectTests, "android/app/src/test/java/MainTest.java") {
		t.Fatalf("expected Android impact, err=%v res=%+v", err, androidRes)
	}

	unmapped, err := idx.TestImpact(context.Background(), ws, ImpactRequest{
		Files: []string{"docs/notes.txt"},
	})
	if err != nil || !unmapped.Incomplete || unmapped.Confidence != "low" {
		t.Fatalf("expected low confidence/incomplete for unmapped file: err=%v res=%+v", err, unmapped)
	}
}

func TestIndexConcurrentCachePartition(t *testing.T) {
	dir, _, ws1 := fixtureWorkspace(t)
	ws2 := Workspace{FS: ws1.FS, Identity: "ws-2", PermissionScope: "other-scope"}
	var idx Index

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ws := ws1
			if i%2 == 1 {
				ws = ws2
			}
			if _, err := idx.BuildContext(context.Background(), ws, ContextRequest{Query: "Compute"}); err != nil {
				t.Errorf("concurrent BuildContext failed: %v", err)
			}
		}(i)
	}
	wg.Wait()

	// Modify file content and verify version hash updates immediately.
	p := filepath.Join(dir, "pkg", "core", "calc.go")
	data, _ := os.ReadFile(p)
	_ = os.WriteFile(p, append(data, []byte("\nfunc AddedFunc() {}\n")...), 0o644)
	res, err := idx.ReadSymbols(context.Background(), ws1, SymbolRequest{File: "pkg/core/calc.go", Symbols: []string{"AddedFunc"}})
	if err != nil || len(res.Symbols) != 1 || res.Symbols[0].Name != "AddedFunc" {
		t.Fatalf("stale cache after file edit: err=%v res=%+v", err, res)
	}
}

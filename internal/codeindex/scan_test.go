package codeindex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
)

func TestParseCacheJoinCancellationAndEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache parseCache
		key := fingerprint{"project", "read", "a.go", "v1"}
		owner := &document{path: key.path}
		release := make(chan struct{})
		go func() {
			_, _ = cache.get(t.Context(), key, 2, 4096, func() *document {
				<-release
				return owner
			})
		}()
		synctest.Wait()
		unexpected := func() *document { t.Error("duplicate parse"); return &document{} }
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			if _, err := cache.get(ctx, key, 2, 4096, unexpected); !errors.Is(err, context.Canceled) {
				t.Errorf("cancelled waiter: %v", err)
			}
		}()
		go func() {
			if got, err := cache.get(t.Context(), key, 2, 4096, unexpected); err != nil || got != owner {
				t.Errorf("did not join owner: %v", err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		synctest.Wait()
		other := key
		other.scope = "other"
		build := func() *document { return &document{} }
		if got, _ := cache.get(t.Context(), other, 2, 4096, build); got == owner {
			t.Fatal("reused a different permission scope")
		}
		_, _ = cache.get(t.Context(), key, 2, 4096, unexpected)
		changed := key
		changed.version = "v2"
		_, _ = cache.get(t.Context(), changed, 2, 4096, build)
		if len(cache.entries) != 2 || cache.entries[key] == nil || cache.entries[other] != nil || cache.entries[changed] == nil {
			t.Fatal("did not evict only the cold entry")
		}
	})
}

func TestIndexQueuedScanCancellation(t *testing.T) {
	var x Index
	for range 2 {
		if err := x.beginScan(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := x.beginScan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	<-x.scans
	<-x.scans
}

func TestSourceScanBeyondFindLimitAndCacheIsolation(t *testing.T) {
	files := fstest.MapFS{
		"go.mod":          {Data: []byte("module example\n")},
		".git/HEAD":       {Data: []byte("ref: refs/heads/main\n")},
		".gitignore":      {Data: []byte("ignored/\n")},
		"ignored/copy.go": {Data: []byte("package ignored\nfunc (r Reader) Fetch() {}")},
		"hidden/copy.go":  {Data: []byte("package hidden\nfunc (r Reader) Fetch() {}")},
		"unrelated.bin":   {Data: []byte{0}},
		"x/data.go":       {Data: []byte("package x\ntype Reader struct{}\nfunc (r *Reader) Fetch() {}")},
		"z/a_test.go":     {Data: []byte("package z\nfunc TestRun() { Run() }")},
		"z/z_import.go":   {Data: []byte("package z\nimport alias `example/x`\nfunc Run() { var r alias.Reader; r.Fetch() }")},
		"z/other.go":      {Data: []byte("package z\nfunc Unrelated() {}")},
	}
	for i := range 1050 {
		files[fmt.Sprintf("a/f%04d.go", i)] = &fstest.MapFile{Data: []byte("package a\n")}
	}
	ws := Workspace{FS: files, Identity: "project", PermissionScope: "read", Hide: func(p string, _ bool) bool { return p == "hidden" }}
	var idx Index
	impact, err := idx.TestImpact(t.Context(), ws, ImpactRequest{Files: []string{"x/data.go"}})
	if err != nil || impact.Incomplete || !slices.Equal(impact.DirectTests, []string{"z/a_test.go"}) || !slices.Equal(impact.AffectedModules, []string{"x", "z"}) {
		t.Fatalf("reverse import or test lost: %+v %v", impact, err)
	}
	if len(idx.docs.entries) != 2 {
		t.Fatalf("expected only go.mod and target in full cache, got %d", len(idx.docs.entries))
	}
	got, err := idx.ReadSymbols(t.Context(), ws, SymbolRequest{Symbols: []string{"(*Reader).Fetch"}, IncludeCallers: true})
	if err != nil || got.Truncated || len(got.Symbols) != 1 || got.Symbols[0].Path != "x/data.go" || !slices.ContainsFunc(got.Symbols[0].Callers, func(ref SymbolReference) bool {
		return ref.Kind == "call" && ref.Path == "z/z_import.go"
	}) {
		t.Fatalf("bad definition or caller: %+v %v", got, err)
	}
	files["z/z_import.go"].Data = []byte("package z\nfunc Run() {}")
	impact, err = idx.TestImpact(t.Context(), ws, ImpactRequest{Files: []string{"x/data.go"}})
	if err != nil || impact.Incomplete || !slices.Equal(impact.AffectedModules, []string{"x"}) {
		t.Fatalf("stale import: %+v %v", impact, err)
	}
}

func TestImpactCompactKeepsEvidenceAndCommands(t *testing.T) {
	files := fstest.MapFS{
		"go.mod":          {Data: []byte("module example\n")},
		"core/a.go":       {Data: []byte("package core\nfunc (x T) Run() {}")},
		"core/a_test.go":  {Data: []byte("package core\n")},
		"core/b_test.go":  {Data: []byte("package core\nfunc TestB() { x.Run() }")},
		"app/use_test.go": {Data: []byte("package app\nimport _ \"example/core\"")},
		"other/b.go":      {Data: []byte("package other\nfunc (x Other) Run() {}")},
	}
	for i := range 50 {
		files[fmt.Sprintf("app/a%02d_test.go", i)] = &fstest.MapFile{Data: []byte("package app\n")}
	}
	ws := Workspace{FS: files}
	var idx Index
	req := ImpactRequest{Files: []string{"core/a.go"}, Symbols: []string{"Run"}}
	got, err := idx.TestImpact(t.Context(), ws, req)
	if err != nil || got.Incomplete || got.OmittedPackageTests != 50 || !slices.Equal(got.DirectTests, []string{"app/use_test.go", "core/a_test.go", "core/b_test.go"}) ||
		len(got.SuggestedChecks) != 1 || !slices.Equal(got.SuggestedChecks[0].Argv, []string{"go", "test", "-race", "./app", "./core"}) {
		t.Fatalf("direct: %+v %v", got, err)
	}
	req.Scope = "expanded"
	all, err := idx.TestImpact(t.Context(), ws, req)
	if err != nil || all.Incomplete || all.OmittedPackageTests != 0 || len(all.DirectTests) != 53 || !slices.Contains(all.AffectedModules, "other") {
		t.Fatalf("expanded: %+v %v", all, err)
	}
}

func TestSourceScanCancellationAndLimits(t *testing.T) {
	files := fstest.MapFS{"a.go": {Data: []byte("package a\nfunc Work() {}\nfunc call() {\n" + strings.Repeat("Work()\n", 33) + "}")}}
	ws := Workspace{FS: files}
	var idx Index
	req := SymbolRequest{File: "a.go", Symbols: []string{"Work"}, IncludeCallers: true}
	got, err := idx.ReadSymbols(t.Context(), ws, req)
	if err != nil || !got.Truncated || len(got.Symbols) != 1 || len(got.Symbols[0].Callers) != 32 {
		t.Fatalf("caller limit: %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := idx.ReadSymbols(ctx, ws, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := idx.TestImpact(ctx, ws, ImpactRequest{Files: []string{"a.go"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	files["bad.go"] = &fstest.MapFile{Data: []byte{0}}
	result, err := idx.TestImpact(t.Context(), ws, ImpactRequest{Files: []string{"a.go"}})
	if err != nil || !result.Incomplete || !slices.Contains(result.Reasons, "index_partial") {
		t.Fatalf("unreadable candidate not reported: %+v %v", result, err)
	}
}

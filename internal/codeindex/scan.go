package codeindex

import (
	"bytes"
	"context"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"

	"botsteam/internal/search"
)

type sourceQuery struct {
	symbols []string
	files   []string
	impact  bool
}

func (q sourceQuery) candidate(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	if ext == ".go" || isJSFile(ext) && (len(q.symbols) != 0 || isTestFile(p)) {
		return true
	}
	return q.impact && (p == "go.mod" || slices.Contains(q.files, p) ||
		(ext == ".java" || ext == ".kt") && isTestFile(p))
}

// Qualified names need not occur verbatim: (*T).Method is declared as func (t *T) Method.
func (q sourceQuery) matches(data []byte) bool {
	for _, sym := range q.symbols {
		if bytes.Contains(data, []byte(sym[strings.LastIndexByte(sym, '.')+1:])) {
			return true
		}
	}
	return false
}

func (x *Index) scanSources(ctx context.Context, w Workspace, q sourceQuery) ([]*document, bool, error) {
	if err := x.beginScan(ctx); err != nil {
		return nil, false, err
	}
	defer func() { <-x.scans }()
	paths, err := search.IndexPaths(ctx, w.FS, func(p string, dir bool) bool {
		if path.Base(p) == ".gitignore" {
			return w.Hide != nil && w.Hide(p, dir)
		}
		return !dir && !q.candidate(p) || w.hidden(p, dir)
	})
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err != nil {
		return nil, false, ErrUnavailable
	}
	type source struct {
		path string
		data []byte
	}
	read := func(_ context.Context, p string) source {
		data, _ := readSource(w, p)
		return source{p, data}
	}
	paths.Paths = slices.DeleteFunc(paths.Paths, func(p string) bool { return path.Base(p) == ".gitignore" })
	partial := paths.Truncated
	remaining := 64 << 20
	var docs []*document
	for src := range search.ScanPaths(ctx, paths.Paths, read) {
		p, data := src.path, src.data
		if data == nil {
			partial = true
			continue
		}
		remaining -= len(data)
		if remaining < 0 {
			partial = true
			break
		}
		full := slices.Contains(q.files, p) || p == "go.mod" || q.matches(data)
		if !full && !q.impact {
			continue
		}
		d, err := x.parse(ctx, w, p, data, !full)
		if err != nil {
			return nil, false, err
		}
		remaining -= 16*len(d.lines) + 64*len(d.refs) + 96*len(d.defs) + 16*len(d.imports)
		if remaining < 0 {
			partial = true
			break
		}
		docs = append(docs, d)
		partial = partial || d.partial
	}
	return docs, partial, ctx.Err()
}

// A dependency-only view must never enter the full document cache.
func importSummary(p string, data []byte) *document {
	d := &document{path: p}
	switch {
	case path.Ext(p) == ".go":
		file, err := parser.ParseFile(token.NewFileSet(), p, data, parser.ImportsOnly|parser.SkipObjectResolution)
		d.partial = err != nil
		if file != nil {
			d.goImports(file)
		}
	case isJSFile(path.Ext(p)) && isTestFile(p):
		d.text = string(data)
		d.jsImports()
		for i, imp := range d.imports {
			d.imports[i] = strings.Clone(imp)
		}
		d.text = ""
	}
	return d
}

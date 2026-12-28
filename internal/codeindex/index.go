// Package codeindex builds read-only source views on the execution host.
package codeindex

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
	"botsteam/internal/search"
)

var (
	ErrInvalid     = errors.New("invalid code index request")
	ErrUnavailable = errors.New("code index path unavailable")
)

// Workspace must be frozen by the caller. FS must support concurrent reads
// with root confinement and no-follow opens (use RootFS locally). Hide also excludes app data.
// Include execution generation and authority/epoch in Identity and effective
// grants in PermissionScope. Without both identifiers caching is disabled.
type Workspace struct {
	FS                        fs.FS
	Hide                      search.Hide
	Identity, PermissionScope string
}

// RootFS borrows a pinned root; the caller retains ownership.
func RootFS(root *os.Root) fs.FS { return rooted{root} }

type rooted struct{ root *os.Root }

func (r rooted) Open(name string) (fs.File, error) {
	if !valid(name) {
		return nil, fs.ErrInvalid
	}
	dir := r.root
	defer func() {
		if dir != r.root {
			dir.Close()
		}
	}()
	for part := range strings.SplitSeq(name, "/") {
		before, err := dir.Lstat(part)
		if err != nil {
			return nil, err
		}
		if !before.IsDir() {
			if part != path.Base(name) || !before.Mode().IsRegular() {
				return nil, fs.ErrInvalid
			}
			return safefile.OpenRegular(dir, part)
		}
		next, err := dir.OpenRoot(part)
		if err != nil {
			return nil, err
		}
		if dir != r.root {
			dir.Close()
		}
		dir = next
		opened, err := dir.Stat(".")
		if err != nil || !os.SameFile(before, opened) {
			return nil, fs.ErrInvalid
		}
	}
	return dir.Open(".")
}

func valid(p string) bool {
	return fs.ValidPath(p) && len(p) <= 4096 && strings.TrimSpace(p) == p && !strings.ContainsAny(p, "\\:") && strings.IndexFunc(p, unicode.IsControl) < 0
}
func (w Workspace) hidden(p string, dir bool) bool {
	if !valid(p) || permissions.ClassifyPath(p) != permissions.PathNormal || w.Hide != nil && w.Hide(p, dir) {
		return true
	}
	b := strings.ToLower(path.Base(p))
	return strings.HasPrefix(b, ".") && b != "." || b == "node_modules" || b == "__pycache__" || strings.HasSuffix(b, ".pem") || strings.HasSuffix(b, ".key")
}

// Start at the root even for a single file: search then applies ancestor
// ignore rules, link checks and the caller's directory policy before descent.
func (w Workspace) paths(ctx context.Context, start string) ([]string, bool, error) {
	if start == "" {
		start = "."
	}
	if !valid(start) || w.FS == nil {
		return nil, false, ErrInvalid
	}
	seen := start == "."
	hide := func(p string, dir bool) bool {
		if path.Base(p) == ".gitignore" {
			return w.Hide != nil && w.Hide(p, dir)
		}
		if w.hidden(p, dir) {
			return true
		}
		if p == start {
			seen = true
		}
		return start != "." && p != start && !strings.HasPrefix(p, start+"/") && !(dir && strings.HasPrefix(start, p+"/"))
	}
	out, err := search.IndexPaths(ctx, w.FS, hide)
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil || !seen || path.Base(start) == ".gitignore" {
		return nil, false, ErrUnavailable
	}
	return slices.DeleteFunc(out.Paths, func(p string) bool { return path.Base(p) == ".gitignore" }), out.Truncated, nil
}

type fingerprint struct{ workspace, scope, path, version string }

// Index's zero value is ready for concurrent use. Cached documents are
// immutable; every lookup requires a fresh authorized read and content hash.
type Index struct {
	docs, summaries parseCache
	once            sync.Once
	scans           chan struct{}
}

type parseCache struct {
	mu      sync.Mutex
	entries map[fingerprint]*parseEntry
	recent  list.List
	weight  int
}

type parseEntry struct {
	key   fingerprint
	ready chan struct{}
	pos   *list.Element
	doc   *document
	cost  int
}
type document struct {
	path, version, text, pkg string
	lines                    []string
	defs                     []definition
	refs                     []reference
	imports                  []string
	partial                  bool
}

func (x *Index) read(ctx context.Context, w Workspace, p string) (*document, error) {
	data, err := readSource(w, p)
	if err != nil {
		return nil, err
	}
	return x.parse(ctx, w, p, data, false)
}

func readSource(w Workspace, p string) ([]byte, error) {
	f, err := w.FS.Open(p)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > search.MaxFileBytes {
		return nil, ErrUnavailable
	}
	data := make([]byte, st.Size()+1)
	n, err := io.ReadFull(f, data)
	if (err != io.ErrUnexpectedEOF && err != io.EOF) || int64(n) != st.Size() || bytes.IndexByte(data[:n], 0) >= 0 || !utf8.Valid(data[:n]) {
		return nil, ErrUnavailable
	}
	return data[:n], nil
}

func (x *Index) parse(ctx context.Context, w Workspace, p string, data []byte, summary bool) (*document, error) {
	sum := sha256.Sum256(data)
	key := fingerprint{w.Identity, w.PermissionScope, p, hex.EncodeToString(sum[:])}
	build := func() *document {
		if summary {
			return importSummary(p, data)
		}
		d := &document{path: p, text: string(data), version: key.version}
		d.lines = strings.Split(d.text, "\n")
		switch path.Ext(p) {
		case ".go":
			d.parseGo()
		case ".js", ".jsx", ".ts", ".tsx", ".cjs", ".mjs", ".mts", ".cts":
			d.parseJS()
		}
		return d
	}
	if w.Identity == "" || w.PermissionScope == "" {
		return build(), nil
	}
	if summary {
		return x.summaries.get(ctx, key, 4096, 4<<20, build)
	}
	return x.docs.get(ctx, key, 2048, 28<<20, build)
}

// Join only identical, freshly authorized bytes. The owner parses outside the
// lock; cancelling a waiter never invalidates another Bot's work.
func (c *parseCache) get(ctx context.Context, key fingerprint, limit, budget int, build func() *document) (*document, error) {
	c.mu.Lock()
	if e := c.entries[key]; e != nil {
		if e.pos != nil {
			c.recent.MoveToFront(e.pos)
		}
		c.mu.Unlock()
		select {
		case <-e.ready:
			return e.doc, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.entries == nil {
		c.entries = make(map[fingerprint]*parseEntry)
	}
	e := &parseEntry{key: key, ready: make(chan struct{})}
	c.entries[key] = e
	c.mu.Unlock()
	d := build()
	cost := 384 + len(key.path) + len(key.version) + len(d.text) + len(d.lines)*16 + len(d.refs)*64 + len(d.defs)*96
	for _, imp := range d.imports {
		cost += 16 + len(imp)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e.doc, e.cost = d, cost
	close(e.ready)
	if cost > budget {
		delete(c.entries, key)
		return d, nil
	}
	for c.recent.Len() >= limit || c.weight+cost > budget {
		old := c.recent.Remove(c.recent.Back()).(*parseEntry)
		delete(c.entries, old.key)
		c.weight -= old.cost
	}
	e.pos = c.recent.PushFront(e)
	c.weight += cost
	return d, nil
}

func (x *Index) beginScan(ctx context.Context) error {
	x.once.Do(func() { x.scans = make(chan struct{}, 2) })
	select {
	case x.scans <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (x *Index) scan(ctx context.Context, w Workspace, start string) ([]*document, bool, error) {
	if err := x.beginScan(ctx); err != nil {
		return nil, false, err
	}
	defer func() { <-x.scans }()
	paths, partial, err := w.paths(ctx, start)
	if err != nil {
		return nil, false, err
	}
	var docs []*document
	remaining := 64 << 20
	for _, p := range paths {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		d, err := x.read(ctx, w, p)
		if err != nil {
			if p == start {
				return nil, false, err
			}
			partial = true
			continue
		}
		remaining -= len(d.text) + 16*len(d.lines) + 64*len(d.refs) + 96*len(d.defs)
		if remaining < 0 {
			partial = true
			break
		}
		docs = append(docs, d)
		partial = partial || d.partial
	}
	return docs, partial, ctx.Err()
}

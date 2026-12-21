package search

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"botsteam/internal/safefile"
)

const (
	mapEntries = 20000
	mapFiles   = 2048
	mapBytes   = 4 << 20
	mapSource  = 256 << 10
	mapBudget  = 1500
)

var mapSlots = make(chan struct{}, 2)

type MapScope struct {
	Project, Root string
	Revision      int64
}
type MapResult struct {
	Path      string   `json:"path"`
	Files     int      `json:"files"`
	Truncated bool     `json:"truncated"`
	Entries   []string `json:"entries"`
}

type mapWalk struct {
	ctx               context.Context
	root              *os.Root
	dirs              map[string]os.FileInfo
	remaining, bytes  int
	truncated, unsafe bool
}

// Pin each component before opening the next. Root alone permits links to
// protected siblings inside the workspace.
func (m *mapWalk) directory(rel string) (*os.Root, error) {
	dir, err := m.root.OpenRoot(".")
	if err != nil || rel == "." {
		return dir, err
	}
	prefix := "."
	for part := range strings.SplitSeq(rel, "/") {
		prefix = path.Join(prefix, part)
		before, e := dir.Lstat(part)
		if e != nil || !before.IsDir() || m.dirs[prefix] != nil && !os.SameFile(before, m.dirs[prefix]) {
			dir.Close()
			return nil, fs.ErrPermission
		}
		next, e := dir.OpenRoot(part)
		dir.Close()
		if e != nil {
			return nil, e
		}
		st, e := next.Stat(".")
		if e != nil || !os.SameFile(before, st) {
			next.Close()
			return nil, fs.ErrPermission
		}
		m.dirs[prefix] = st
		dir = next
	}
	return dir, nil
}

func (m *mapWalk) open(rel string) (*os.File, error) {
	dir, err := m.directory(path.Dir(rel))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return safefile.OpenRegular(dir, path.Base(rel))
}

// Ignore rules and sources share one byte budget. A concurrent growth or
// short read must not silently turn into an unfiltered walk.
type mapIgnoreFile struct {
	*os.File
	walk      *mapWalk
	remaining int64
}

func (f *mapIgnoreFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p[:min(int64(len(p)), f.remaining+1)])
	f.remaining -= int64(n)
	f.walk.bytes -= n
	if f.remaining < 0 || err != nil && (err != io.EOF || f.remaining != 0) || bytes.IndexByte(p[:n], 0) >= 0 {
		f.walk.unsafe = true
		return 0, fs.ErrInvalid
	}
	return n, err
}

func (m *mapWalk) Open(rel string) (fs.File, error) {
	f, err := m.open(rel)
	if err != nil {
		m.unsafe = true
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || st.Size() > MaxFileBytes || st.Size() >= int64(m.bytes) {
		f.Close()
		m.unsafe = true
		return nil, fs.ErrPermission
	}
	return &mapIgnoreFile{f, m, st.Size()}, nil
}

func (m *mapWalk) ReadDir(rel string) ([]fs.DirEntry, error) {
	dir, err := m.directory(rel)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(m.remaining + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > m.remaining {
		m.truncated = true
		m.remaining = 0
		return nil, fs.ErrInvalid
	}
	m.remaining -= len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func (m *mapWalk) paths(start string, hide Hide) []string {
	filter := newIgnoreFS(m.ctx, m, ".", hide)
	var paths []string
	var visit func(string)
	visit = func(dir string) {
		if m.ctx.Err() != nil || len(paths) >= mapFiles || m.remaining == 0 || len(dir) > 1024 || strings.Count(dir, "/") >= 48 {
			m.truncated = true
			return
		}
		entries, err := filter.ReadDir(dir)
		if err != nil || m.unsafe {
			m.truncated = true
			return
		}
		for _, e := range entries {
			if m.ctx.Err() != nil || len(paths) >= mapFiles || m.unsafe {
				m.truncated = true
				return
			}
			rel := path.Join(dir, e.Name())
			if start != "." && rel != start && !strings.HasPrefix(start, rel+"/") && !strings.HasPrefix(rel, start+"/") {
				continue
			}
			if !fs.ValidPath(rel) || strings.Contains(rel, `\`) || e.Type()&fs.ModeSymlink != 0 || hide != nil && hide(rel, e.IsDir()) {
				continue
			}
			if e.IsDir() {
				if !noiseDirs[e.Name()] {
					visit(rel)
				}
				continue
			}
			if e.Type().IsRegular() && !strings.HasPrefix(start, rel+"/") {
				paths = append(paths, rel)
			}
		}
	}
	visit(".")
	slices.SortFunc(paths, func(a, b string) int {
		if n := cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")); n != 0 {
			return n
		}
		return cmp.Compare(a, b)
	})
	return paths
}

type mapKey struct {
	Scope          MapScope
	Path           string
	Size, Modified int64
	Version        int
	Digest         [32]byte
}
type mapItem struct {
	key        mapKey
	root, file os.FileInfo
	lines      []string
	cut        bool
}

var mapCache struct {
	sync.Mutex
	list.List
}

func symbols(key mapKey, root, file os.FileInfo, data []byte) ([]string, bool) {
	mapCache.Lock()
	for el := mapCache.Front(); el != nil; el = el.Next() {
		it := el.Value.(mapItem)
		if it.key == key && os.SameFile(root, it.root) && os.SameFile(file, it.file) {
			mapCache.MoveToFront(el)
			mapCache.Unlock()
			return it.lines, it.cut
		}
	}
	mapCache.Unlock()
	lines, cut := parseSymbols(data)
	mapCache.Lock()
	defer mapCache.Unlock()
	mapCache.PushFront(mapItem{key, root, file, lines, cut})
	if mapCache.Len() > 256 {
		mapCache.Remove(mapCache.Back())
	}
	return lines, cut
}

func parseSymbols(data []byte) ([]string, bool) {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "", data, parser.SkipObjectResolution)
	if err != nil {
		return nil, true
	}
	var lines []string
	size := 0
	add := func(pos token.Pos, s string) bool {
		line := strconv.Itoa(set.PositionFor(pos, false).Line) + " " + s
		size += len(line)
		if size > mapBudget {
			return false
		}
		lines = append(lines, line)
		return true
	}
	if !add(file.Name.Pos(), "package "+file.Name.Name) {
		return nil, true
	}
	cut := false
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if t, ok := spec.(*ast.TypeSpec); ok && t.Name.IsExported() && !add(t.Pos(), "type "+t.Name.Name) {
					return lines, true
				}
			}
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			d.Body = nil
			safe := d.End()-d.Pos() <= 4096
			ast.Inspect(d, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind != token.INT {
						safe = false
					}
				case *ast.FuncLit:
					safe = false
				case *ast.Field:
					if x.Tag != nil {
						x.Tag = nil
						cut = true
					}
				}
				return safe
			})
			var b strings.Builder
			if !safe || format.Node(&b, token.NewFileSet(), d) != nil {
				cut = true
				if !add(d.Pos(), "func "+d.Name.Name) {
					return lines, true
				}
				continue
			}
			if !add(d.Pos(), b.String()) {
				return lines, true
			}
		}
	}
	return lines, cut
}

func (m *mapWalk) scan(scope MapScope, root os.FileInfo, rel string) ([]string, bool) {
	f, err := m.open(rel)
	if err != nil {
		return nil, true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > mapSource || st.Size()+1 > int64(m.bytes) {
		return nil, true
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	m.bytes -= len(data)
	after, e := f.Stat()
	if err != nil || e != nil || int64(len(data)) != st.Size() || after.Size() != st.Size() || after.ModTime() != st.ModTime() {
		return nil, true
	}
	key := mapKey{scope, rel, st.Size(), st.ModTime().UnixNano(), 1, sha256.Sum256(data)}
	return symbols(key, root, st, data)
}

// RepoMap returns navigation hints, not a substitute for reading the file.
func RepoMap(ctx context.Context, root *os.Root, scope MapScope, start string, hide Hide) (MapResult, error) {
	start, err := Clean(start)
	if err != nil || len(start) > 256 || !fs.ValidPath(start) {
		return MapResult{}, ErrInvalid
	}
	out := MapResult{Path: start, Entries: []string{}}
	fits := func() bool {
		raw, _ := json.Marshal(out)
		quoted, _ := json.Marshal(string(raw))
		// Reserve space for the text content envelope in addition to JSON escaping.
		return len(quoted)+128 <= mapBudget
	}
	if !fits() {
		return MapResult{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	select {
	case mapSlots <- struct{}{}:
		defer func() { <-mapSlots }()
	case <-ctx.Done():
		return MapResult{}, ctx.Err()
	}
	st, err := root.Stat(".")
	if err != nil {
		return MapResult{}, err
	}
	m := mapWalk{ctx: ctx, root: root, dirs: make(map[string]os.FileInfo), remaining: mapEntries, bytes: mapBytes}
	paths := m.paths(start, hide)
	out.Files = len(paths)
	out.Truncated = m.truncated
	if !fits() {
		return MapResult{}, ErrInvalid
	}
	for _, rel := range paths {
		if ctx.Err() != nil {
			out.Truncated = true
			break
		}
		out.Entries = append(out.Entries, rel)
		if !fits() {
			out.Entries = out.Entries[:len(out.Entries)-1]
			out.Truncated = true
			break
		}
		if !strings.HasSuffix(rel, ".go") {
			continue
		}
		lines, cut := m.scan(scope, st, rel)
		out.Truncated = out.Truncated || cut
		for _, line := range lines {
			last := len(out.Entries) - 1
			prev := out.Entries[last]
			out.Entries[last] += "\n" + line
			if !fits() {
				out.Entries[last] = prev
				out.Truncated = true
				return out, nil
			}
		}
	}
	out.Truncated = out.Truncated || ctx.Err() != nil
	return out, nil
}

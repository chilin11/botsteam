package search

import (
	"context"
	"io/fs"
	"path"
	"strings"
)

// Stay inside the caller's FS, including on SSH. Neither a host checkout
// path nor permission to invoke Git can be inferred from an fs.File.
type ignoreFS struct {
	fs.FS
	ctx           context.Context
	hide          Hide
	git, excluded bool
	rules         []ignoreRule
}

type ignoreRule struct {
	prefix                    string
	pattern                   []string
	negate, dirOnly, basename bool
}

func newIgnoreFS(ctx context.Context, fsys fs.FS, start string, hide Hide) *ignoreFS {
	f := &ignoreFS{ctx: ctx, FS: fsys, hide: hide}
	if start == "." {
		return f
	}
	// WalkDir starts at the requested path; inherit rules from its parents.
	dir := "."
	for name := range strings.SplitSeq(start, "/") {
		if ctx.Err() != nil {
			break
		}
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			break
		}
		f.load(dir, entries)
		var child fs.DirEntry
		for _, e := range entries {
			if e.Name() == name {
				child = e
				break
			}
		}
		if child == nil || child.Type()&fs.ModeSymlink != 0 {
			break
		}
		dir = path.Join(dir, name)
		if f.ignored(dir, child.IsDir()) {
			f.excluded = true
			break
		}
	}
	return f
}

func (f *ignoreFS) Stat(name string) (fs.FileInfo, error) { return fs.Stat(f.FS, name) }

func (f *ignoreFS) ReadDir(dir string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, dir)
	if err != nil {
		return entries, err
	}
	f.load(dir, entries)
	if len(f.rules) == 0 {
		return entries, nil
	}
	kept := make([]fs.DirEntry, 0, len(entries))
	for _, e := range entries {
		if err := f.ctx.Err(); err != nil {
			return nil, err
		}
		if !f.ignored(path.Join(dir, e.Name()), e.IsDir()) {
			kept = append(kept, e)
		}
	}
	return kept, nil
}

func (f *ignoreFS) load(dir string, entries []fs.DirEntry) {
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}
	// WalkDir is depth-first; discard rules from completed sibling trees.
	for n := len(f.rules); n > 0 && !strings.HasPrefix(prefix, f.rules[n-1].prefix); n-- {
		f.rules = f.rules[:n-1]
	}
	hasIgnore := false
	for _, e := range entries {
		switch e.Name() {
		case ".git":
			if dir == "." && (e.IsDir() || e.Type().IsRegular()) {
				f.git = true
			}
		case ".gitignore":
			hasIgnore = e.Type().IsRegular()
		}
	}
	name := prefix + ".gitignore"
	if !f.git || !hasIgnore || f.hide != nil && f.hide(name, false) {
		return
	}
	data, ok := readText(f.FS, name)
	if !ok {
		return
	}
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = strings.TrimSuffix(line, " ")
		}
		if line == "" || line[0] == '#' {
			continue
		}
		r := ignoreRule{prefix: prefix, negate: line[0] == '!', dirOnly: strings.HasSuffix(line, "/")}
		line = strings.TrimSuffix(strings.TrimPrefix(line, "!"), "/")
		if line == "" || len(line) > MaxPatternLen {
			continue
		}
		r.basename = !strings.Contains(line, "/")
		r.pattern = strings.Split(strings.TrimPrefix(line, "/"), "/")
		for i, p := range r.pattern {
			r.pattern[i] = strings.ReplaceAll(p, "[!", "[^")
		}
		f.rules = append(f.rules, r)
	}
}

func (f *ignoreFS) ignored(rel string, dir bool) bool {
	base := path.Base(rel)
	var parts []string
	var prefix string
	for i := len(f.rules) - 1; i >= 0; i-- {
		if i%256 == 0 && f.ctx.Err() != nil {
			return false
		}
		r := f.rules[i]
		if r.dirOnly && !dir {
			continue
		}
		if r.basename {
			if ok, _ := path.Match(r.pattern[0], base); ok {
				return !r.negate
			}
			continue
		}
		if parts == nil || prefix != r.prefix {
			prefix = r.prefix
			parts = strings.Split(strings.TrimPrefix(rel, prefix), "/")
		}
		if matchIgnore(r.pattern, parts) {
			return !r.negate
		}
	}
	return false
}

// Retry only the latest ** rather than recursively expanding all splits.
func matchIgnore(pattern, parts []string) bool {
	star, retry := -1, 0
	i, j := 0, 0
	for j < len(parts) {
		if i < len(pattern) {
			if pattern[i] == "**" {
				if i == len(pattern)-1 {
					return true
				}
				star, retry = i, j
				i++
				continue
			}
			if ok, _ := path.Match(pattern[i], parts[j]); ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		retry++
		i, j = star+1, retry
	}
	return i == len(pattern)
}

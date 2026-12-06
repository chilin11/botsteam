// Package search implements the bounded, read-only grep/find/ls model tools
// shared by local projects and the SSH helper.
//
// Callers supply a project-rooted fs.FS. The walk skips enumerated symbolic
// links and special files and bounds the returned output. If links must never
// be followed (including the start path or concurrent changes), the supplied
// filesystem must enforce that on every open. A hide filter is a lexical
// result filter, not a filesystem access boundary.
package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Budgets. Paths are counted against MaxOutputBytes together with line text.
const (
	DefaultMatches = 100
	MaxMatches     = 500
	DefaultPaths   = 200
	MaxPaths       = 1000
	MaxEntries     = 1000
	MaxContext     = 5
	MaxVisited     = 50000
	MaxFileBytes   = 1 << 20
	MaxLineRunes   = 300
	MaxOutputBytes = 64 << 10
	MaxPatternLen  = 1000
)

// noiseDirs are skipped below the starting directory: dependency and cache
// trees that make results huge and are rarely what a search is for. Passing
// such a directory as path searches it explicitly.
var noiseDirs = map[string]bool{".git": true, "node_modules": true, ".gradle": true, "__pycache__": true, ".venv": true, ".next": true}

// ErrInvalid marks bad caller input (path, pattern or glob).
var ErrInvalid = errors.New("invalid search request")

// Hide reports whether a project-relative path must be withheld.
type Hide func(rel string, dir bool) bool

type GrepRequest struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path,omitempty"`
	Glob       string `json:"glob,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
	Literal    bool   `json:"literal,omitempty"`
	Context    int    `json:"context,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}
type Match struct {
	Path   string   `json:"path"`
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}
type GrepResult struct {
	Matches       []Match `json:"matches"`
	FilesSearched int     `json:"files_searched"`
	SkippedFiles  int     `json:"skipped_files,omitempty"` // binary or larger than 1 MiB
	Truncated     bool    `json:"truncated"`
}

type FindRequest struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}
type FindResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
}

type Entry struct {
	Name string `json:"name"`
	Type string `json:"type"` // file, dir, link or other
	Size int64  `json:"size,omitempty"`
}
type ListResult struct {
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}

// Clean normalizes a project-relative start path; "" means the project root.
func Clean(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" {
		return ".", nil
	}
	p = path.Clean(strings.TrimPrefix(p, "./"))
	if strings.ContainsRune(p, 0) || !fs.ValidPath(p) {
		return "", fmt.Errorf("%w: path must be relative to the project", ErrInvalid)
	}
	return p, nil
}

func bound(value, fallback, maximum int) int {
	if value <= 0 {
		return fallback
	}
	return min(value, maximum)
}

// walk visits regular files under start in lexical order, applying the shared
// link/noise/hide rules. visit returns false to stop early.
func walk(ctx context.Context, fsys fs.FS, start string, hide Hide, visit func(rel string, d fs.DirEntry) bool) (truncated bool, err error) {
	visited := 0
	err = fs.WalkDir(fsys, start, func(rel string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if rel == start {
				return err
			}
			return nil // unreadable subtree: skip, do not abort the search
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if rel != start && (noiseDirs[d.Name()] || hide != nil && hide(rel, true)) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || hide != nil && hide(rel, false) {
			return nil
		}
		if visited++; visited > MaxVisited {
			truncated = true
			return fs.SkipAll
		}
		if !visit(rel, d) {
			truncated = true
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%w: path does not exist", ErrInvalid)
	}
	return truncated, err
}

// Grep searches text files for a regular expression (RE2 syntax, linear time).
func Grep(ctx context.Context, fsys fs.FS, req GrepRequest, hide Hide) (GrepResult, error) {
	out := GrepResult{Matches: []Match{}}
	if req.Pattern == "" || len(req.Pattern) > MaxPatternLen {
		return out, fmt.Errorf("%w: pattern is required (at most %d bytes)", ErrInvalid, MaxPatternLen)
	}
	start, err := Clean(req.Path)
	if err != nil {
		return out, err
	}
	expr := req.Pattern
	if req.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if req.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		// Models often mean fixed text such as "save(|load(": say how to fix
		// it so the next call succeeds instead of repeating the same pattern.
		return out, fmt.Errorf("%w: %v (pattern is a Go RE2 regex: escape metacharacters such as ( [ { . with a backslash, or pass literal:true for fixed text)", ErrInvalid, err)
	}
	var glob *Glob
	if req.Glob != "" {
		if glob, err = CompileGlob(req.Glob); err != nil {
			return out, err
		}
	}
	limit, around := bound(req.Limit, DefaultMatches, MaxMatches), min(max(req.Context, 0), MaxContext)
	budget := MaxOutputBytes
	out.Truncated, err = walk(ctx, fsys, start, hide, func(rel string, _ fs.DirEntry) bool {
		if glob != nil && !glob.Match(rel) {
			return true
		}
		data, ok := readText(fsys, rel)
		if !ok {
			out.SkippedFiles++
			return true
		}
		out.FilesSearched++
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if !re.MatchString(line) {
				continue
			}
			m := Match{Path: rel, Line: i + 1, Text: clip(strings.TrimSuffix(line, "\r"))}
			for j := max(0, i-around); j < i; j++ {
				m.Before = append(m.Before, clip(strings.TrimSuffix(lines[j], "\r")))
			}
			for j := i + 1; j <= min(len(lines)-1, i+around); j++ {
				m.After = append(m.After, clip(strings.TrimSuffix(lines[j], "\r")))
			}
			if budget -= size(m); budget < 0 || len(out.Matches) >= limit {
				return false
			}
			out.Matches = append(out.Matches, m)
		}
		return true
	})
	return out, err
}

// Find lists regular files whose project-relative path matches a glob.
func Find(ctx context.Context, fsys fs.FS, req FindRequest, hide Hide) (FindResult, error) {
	out := FindResult{Paths: []string{}}
	start, err := Clean(req.Path)
	if err != nil {
		return out, err
	}
	glob, err := CompileGlob(req.Pattern)
	if err != nil {
		return out, err
	}
	limit, budget := bound(req.Limit, DefaultPaths, MaxPaths), MaxOutputBytes
	out.Truncated, err = walk(ctx, fsys, start, hide, func(rel string, _ fs.DirEntry) bool {
		if !glob.Match(rel) {
			return true
		}
		if budget -= len(rel) + 4; budget < 0 || len(out.Paths) >= limit {
			return false
		}
		out.Paths = append(out.Paths, rel)
		return true
	})
	return out, err
}

// List returns one directory's direct entries without following links.
func List(ctx context.Context, fsys fs.FS, p string, hide Hide) (ListResult, error) {
	start, err := Clean(p)
	if err != nil {
		return ListResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return ListResult{}, err
	}
	entries, err := fs.ReadDir(fsys, start)
	if errors.Is(err, fs.ErrNotExist) {
		return ListResult{}, fmt.Errorf("%w: directory does not exist", ErrInvalid)
	}
	if err != nil {
		return ListResult{}, err
	}
	out := ListResult{Path: start, Entries: []Entry{}}
	for _, d := range entries {
		rel := path.Join(start, d.Name())
		if hide != nil && hide(rel, d.IsDir()) {
			continue
		}
		if len(out.Entries) >= MaxEntries {
			out.Truncated = true
			break
		}
		e := Entry{Name: d.Name(), Type: "other"}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			e.Type = "link"
		case d.IsDir():
			e.Type = "dir"
		case d.Type().IsRegular():
			e.Type = "file"
			if info, infoErr := d.Info(); infoErr == nil {
				e.Size = info.Size()
			}
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

// readText returns a file's bytes when it is small, non-binary text.
func readText(fsys fs.FS, rel string) ([]byte, bool) {
	f, err := fsys.Open(rel)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(data) > MaxFileBytes || bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
		return nil, false
	}
	return data, true
}

func clip(line string) string {
	if utf8.RuneCountInString(line) <= MaxLineRunes {
		return line
	}
	return string([]rune(line)[:MaxLineRunes]) + "…"
}

func size(m Match) int {
	n := len(m.Path) + len(m.Text) + 16
	for _, s := range m.Before {
		n += len(s) + 4
	}
	for _, s := range m.After {
		n += len(s) + 4
	}
	return n
}

// Run dispatches one tool call. grep, find and ls share one argument object
// (GrepRequest is the superset); find reads pattern as a glob.
func Run(ctx context.Context, fsys fs.FS, tool string, req GrepRequest, hide Hide) (any, error) {
	switch tool {
	case "grep":
		return Grep(ctx, fsys, req, hide)
	case "find":
		return Find(ctx, fsys, FindRequest{Pattern: req.Pattern, Path: req.Path, Limit: req.Limit}, hide)
	case "ls":
		return List(ctx, fsys, req.Path, hide)
	default:
		return nil, fmt.Errorf("%w: unknown search tool %q", ErrInvalid, tool)
	}
}

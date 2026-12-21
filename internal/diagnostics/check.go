// Package diagnostics compares syntax errors in two immutable publication inputs.
package diagnostics

import (
	"cmp"
	"context"
	"encoding/json"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

const maxBytes = 512 << 10

var slots = make(chan struct{}, 2)

type Issue struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Result struct {
	Status    string  `json:"status"`
	Source    string  `json:"source,omitempty"`
	Reason    string  `json:"reason,omitempty"`
	Errors    []Issue `json:"new_errors"`
	Truncated bool    `json:"truncated"`
}

type Edit struct {
	Path, Before, After     string
	Existed, Exact, Private bool
}

// LineMap maps one-based unchanged lines from the new text to the old text.
type LineMap func(before, after string) (map[int]int, bool)
type parseFunc func(context.Context, string) ([]Issue, string)

func skipped(reason string) Result { return Result{Status: "skipped", Reason: reason} }

func Check(ctx context.Context, edit Edit, lines LineMap) Result {
	if os.Getenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS") == "0" {
		return skipped("disabled")
	}
	if !edit.Exact {
		return skipped("baseline_unknown")
	}
	if len(edit.After) > maxBytes || len(edit.Before) > maxBytes {
		return skipped("limit")
	}
	if edit.Private || !filepath.IsLocal(edit.Path) || permissions.ClassifyPath(edit.Path) != permissions.PathNormal {
		return skipped("private")
	}
	for _, src := range []string{edit.Before, edit.After} {
		if !utf8.ValidString(src) || strings.IndexByte(src, 0) >= 0 {
			return skipped("unsupported")
		}
	}
	ext := strings.ToLower(filepath.Ext(edit.Path))
	switch ext {
	case ".go":
		return check(ctx, edit, lines, "go/parser", parseGo)
	case ".py":
		return check(ctx, edit, lines, "python/compile", parsePython)
	case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts":
		return check(ctx, edit, lines, "node/syntax", func(ctx context.Context, src string) ([]Issue, string) { return parseNode(ctx, ext, src) })
	default:
		return skipped("unsupported")
	}
}

func check(ctx context.Context, edit Edit, lines LineMap, source string, parse parseFunc) Result {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return skipped("timeout")
	}
	select {
	case slots <- struct{}{}:
	default:
		return skipped("busy")
	}
	// go/parser is not interruptible. Keep its slot until it actually returns.
	done := make(chan Result, 1)
	go func() {
		result := compare(ctx, edit, lines, source, parse)
		<-slots
		done <- result
	}()
	select {
	case r := <-done:
		if ctx.Err() != nil {
			return skipped("timeout")
		}
		return r
	case <-ctx.Done():
		return skipped("timeout")
	}
}

func compare(ctx context.Context, edit Edit, lines LineMap, source string, parse parseFunc) Result {
	var old []Issue
	var reason string
	if edit.Existed {
		old, reason = parse(ctx, edit.Before)
		if reason != "" {
			return skipped(reason)
		}
	}
	if ctx.Err() != nil {
		return skipped("timeout")
	}
	next, reason := parse(ctx, edit.After)
	if reason != "" {
		return skipped(reason)
	}
	var mapping map[int]int
	if len(old) > 0 && len(next) > 0 {
		if lines == nil {
			return skipped("baseline_unknown")
		}
		var ok bool
		mapping, ok = lines(edit.Before, edit.After)
		if !ok {
			return skipped("limit")
		}
	}
	return delta(source, old, next, mapping)
}

func delta(source string, old, next []Issue, mapping map[int]int) Result {
	counts := map[Issue]int{}
	for _, e := range old {
		counts[e]++
	}
	var added []Issue
	for _, e := range next {
		key := e
		key.Line = mapping[e.Line]
		if counts[key] > 0 {
			counts[key]--
			continue
		}
		added = append(added, e)
	}
	// An error on an edited line may have merely moved. Suppress ambiguous
	// matches only after accounting for every exact unchanged-line match.
	remaining := map[string]int{}
	for e, n := range counts {
		remaining[e.Code+"\x00"+e.Message] += n
	}
	slices.SortFunc(added, func(a, b Issue) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(a.Code, b.Code), cmp.Compare(a.Message, b.Message))
	})
	out := Result{Status: "checked", Source: source, Errors: []Issue{}}
	seen := map[Issue]bool{}
	for _, e := range added {
		k := e.Code + "\x00" + e.Message
		if remaining[k] > 0 {
			remaining[k]--
			continue
		}
		if seen[e] {
			continue
		}
		seen[e] = true
		out.Errors = append(out.Errors, e)
		raw, _ := json.Marshal(out)
		if len(out.Errors) > 20 || len(raw) > 4096 {
			out.Errors = out.Errors[:len(out.Errors)-1]
			out.Truncated = true
			break
		}
	}
	return out
}

func parseGo(ctx context.Context, src string) ([]Issue, string) {
	fs := token.NewFileSet()
	_, err := parser.ParseFile(fs, "input.go", src, parser.AllErrors|parser.SkipObjectResolution)
	if err == nil {
		return nil, ""
	}
	list, ok := err.(scanner.ErrorList)
	if !ok || len(list) > 512 {
		return nil, "limit"
	}
	f := fs.File(1)
	if f == nil {
		return nil, "unavailable"
	}
	var issues []Issue
	for _, e := range list {
		if ctx.Err() != nil {
			return nil, "timeout"
		}
		pos := f.PositionFor(f.Pos(e.Pos.Offset), false)
		// Do not include quoted source tokens, user-controlled //line names or literals.
		msg, _, _ := strings.Cut(e.Msg, ", found ")
		if !strings.HasPrefix(msg, "expected ") && !strings.HasPrefix(msg, "missing ") {
			msg = "invalid Go syntax"
		}
		issues = append(issues, Issue{pos.Line, pos.Column, "syntax", strings.Join(strings.Fields(msg), " ")})
	}
	return issues, ""
}

package search

import (
	"fmt"
	"path"
	"strings"
)

// Glob matches project-relative slash paths. A pattern without "/" matches
// the base name (like "*.go"); otherwise it matches the whole path, where "**"
// spans any number of directories. One level of {a,b} alternatives is
// supported, e.g. "src/**/*.{ts,tsx}".
type Glob struct{ alternatives [][]string }

func CompileGlob(pattern string) (*Glob, error) {
	pattern = strings.TrimPrefix(strings.TrimSpace(pattern), "./")
	if pattern == "" || len(pattern) > MaxPatternLen || strings.ContainsRune(pattern, 0) {
		return nil, fmt.Errorf("%w: glob pattern is required (at most %d bytes)", ErrInvalid, MaxPatternLen)
	}
	g := &Glob{}
	for _, alt := range expandBraces(pattern) {
		segments := strings.Split(alt, "/")
		if !strings.Contains(alt, "/") {
			segments = []string{"**", alt}
		}
		for _, s := range segments {
			if s == "" {
				return nil, fmt.Errorf("%w: empty path segment in glob %q", ErrInvalid, pattern)
			}
			if _, err := path.Match(s, ""); err != nil {
				return nil, fmt.Errorf("%w: bad glob %q", ErrInvalid, pattern)
			}
		}
		g.alternatives = append(g.alternatives, segments)
	}
	return g, nil
}

func (g *Glob) Match(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, segments := range g.alternatives {
		if matchSegments(segments, parts) {
			return true
		}
	}
	return false
}

func matchSegments(pattern, parts []string) bool {
	if len(pattern) == 0 {
		return len(parts) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(parts); i++ {
			if matchSegments(pattern[1:], parts[i:]) {
				return true
			}
		}
		return false
	}
	if len(parts) == 0 {
		return false
	}
	ok, _ := path.Match(pattern[0], parts[0])
	return ok && matchSegments(pattern[1:], parts[1:])
}

// expandBraces expands the first {a,b,...} group; nested groups are literal.
func expandBraces(pattern string) []string {
	open := strings.IndexByte(pattern, '{')
	end := strings.IndexByte(pattern, '}')
	if open < 0 || end < open {
		return []string{pattern}
	}
	var out []string
	for _, choice := range strings.Split(pattern[open+1:end], ",") {
		out = append(out, pattern[:open]+choice+pattern[end+1:])
	}
	return out
}

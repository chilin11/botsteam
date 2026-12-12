package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// memoryFreshness marks a recalled memory that may be out of date. It never
// hides or rewrites the memory: the model and the user judge it.
type memoryFreshness struct {
	MissingPaths   []string `json:"missing_paths,omitempty"`
	UnverifiedDays int      `json:"unverified_days,omitempty"`
	Note           string   `json:"note"`
}

const (
	memoryUnverifiedAfter = 90 * 24 * time.Hour
	maxMemoryPathChecks   = 8
)

var (
	memoryURLPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)
	// A path-like token after any non-path character (including Han text).
	memoryPathPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9._@+~/-])((?:[A-Za-z]:/|//?)?[A-Za-z0-9._@+-]+(?:/[A-Za-z0-9._@+-]+)+/?)`)
	memoryFileName    = regexp.MustCompile(`\.[A-Za-z0-9]{1,8}$`)
)

// memoryPathRefs returns project-relative paths a memory names: absolute
// paths inside root and relative file paths (with an extension, not a
// domain). Module import paths and other machines' paths are not judged.
func memoryPathRefs(text, root string) []string {
	text = filepath.ToSlash(memoryURLPattern.ReplaceAllString(text, " "))
	seen, out := map[string]bool{}, []string{}
	for _, match := range memoryPathPattern.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimRight(match[1], ".,;:)]}>")
		rel := ""
		if strings.HasPrefix(raw, "/") || strings.ContainsRune(raw, ':') {
			absolute := filepath.FromSlash(raw)
			if !filepath.IsAbs(absolute) {
				continue // a path from another OS
			}
			r, err := filepath.Rel(root, absolute)
			if err != nil || r == "." || !filepath.IsLocal(r) {
				continue
			}
			rel = filepath.ToSlash(r)
		} else {
			first := raw[:strings.IndexByte(raw, '/')]
			if strings.Contains(first, ".") || !memoryFileName.MatchString(raw) || !filepath.IsLocal(filepath.FromSlash(raw)) {
				continue
			}
			rel = strings.TrimPrefix(raw, "./")
		}
		if rel != "" && !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
			if len(out) >= maxMemoryPathChecks {
				break
			}
		}
	}
	return out
}

// memoryFreshnessCheck builds the checker for one task's project. Paths are
// checked only for this project's own local memories; age applies to every
// unverified Bot record.
func (e *Engine) memoryFreshnessCheck(ctx context.Context, projectID string) func(core.MemoryEntry) *memoryFreshness {
	p, _ := e.store.GetProject(ctx, projectID)
	root := memoryLocalRoot(p, projectID)
	return func(m core.MemoryEntry) *memoryFreshness { return memoryFreshnessOf(m, projectID, root, time.Now()) }
}

func memoryLocalRoot(p *core.Project, projectID string) string {
	if p != nil && p.ID == projectID && !core.IsDirectorylessProject(p) && !p.Workspace.IsRemote() && filepath.IsAbs(p.RootPath) {
		return filepath.Clean(p.RootPath) // the declared path is the one records quote
	}
	return ""
}

// One checker per prompt or result set, never retained between requests.
func newMemoryFreshnessCheck(p *core.Project, projectID string) func(core.MemoryEntry) *memoryFreshness {
	root := memoryLocalRoot(p, projectID)
	now := time.Now()
	missing := map[string]bool{}
	return func(m core.MemoryEntry) *memoryFreshness {
		return checkMemoryFreshness(m, projectID, root, now, missing)
	}
}

func memoryFreshnessOf(m core.MemoryEntry, projectID, root string, now time.Time) *memoryFreshness {
	return checkMemoryFreshness(m, projectID, root, now, map[string]bool{})
}
func checkMemoryFreshness(m core.MemoryEntry, projectID, root string, now time.Time, missing map[string]bool) *memoryFreshness {
	f := &memoryFreshness{}
	if root != "" && m.ProjectID == projectID {
		for _, rel := range memoryPathRefs(m.Title+"\n"+m.Content, root) {
			path := filepath.Join(root, filepath.FromSlash(rel))
			if _, seen := missing[path]; !seen {
				_, err := os.Lstat(path)
				missing[path] = os.IsNotExist(err)
			}
			if missing[path] {
				f.MissingPaths = append(f.MissingPaths, store.BoundText(rel, 256))
				if len(f.MissingPaths) == 3 {
					break
				}
			}
		}
	}
	if m.Verification == core.VerificationRecorded && !m.UpdatedAt.IsZero() && now.Sub(m.UpdatedAt) > memoryUnverifiedAfter {
		f.UnverifiedDays = int(now.Sub(m.UpdatedAt) / (24 * time.Hour))
	}
	switch {
	case len(f.MissingPaths) > 0:
		f.Note = "Project paths it names no longer exist; it may be outdated. Verify against the current files before relying on it, and correct or forget it if wrong."
	case f.UnverifiedDays > 0:
		f.Note = "Unverified Bot record not updated for a long time; recheck before relying on it."
	default:
		return nil
	}
	return f
}

// memoryCard is a compact view of an existing memory returned by memory_save.
func memoryCard(m core.MemoryEntry) map[string]any {
	content := m.Content
	if r := []rune(content); len(r) > 160 {
		content = string(r[:160]) + "…"
	}
	return map[string]any{"id": m.ID, "revision": m.Revision, "scope": m.Scope, "title": m.Title, "content": content, "verification": m.Verification, "source": m.Source}
}

// MemoryFreshnessCheck exposes the recall-time staleness signal to the memory
// UI for one project. It returns a nil interface when nothing is flagged.
func (e *Engine) MemoryFreshnessCheck(ctx context.Context, projectID string) func(core.MemoryEntry) any {
	check := e.memoryFreshnessCheck(ctx, projectID)
	return func(m core.MemoryEntry) any {
		if f := check(m); f != nil {
			return f
		}
		return nil
	}
}

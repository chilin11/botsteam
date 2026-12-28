package readbatch

import (
	"container/list"
	"fmt"
	"strings"
	"sync"
)

// WorkspaceKey is shared by all Run scopes that need write invalidations.
type WorkspaceKey struct{ Project, Target, RootIdentity string }
type Key struct {
	WorkspaceKey
	BindingGen                  uint64
	Authority                   string
	Epoch                       uint64
	PermScope, RunID, SessionID string
	ContextGen                  uint64
	Path                        string
}

type Source struct {
	ToolCallID string  `json:"tool_call_id"`
	Index      int     `json:"index"`
	Ranges     []Range `json:"ranges"`
}

type receipt struct {
	key      Key
	version  string
	source   Source
	baseline string
	complete bool
}

// Cache holds only in-memory, immutable delivery receipts. Allocate per Bot.
type Cache struct {
	mu       sync.Mutex
	capacity int
	entries  list.List
}

func NewCache(capacity int) *Cache { return &Cache{capacity: max(1, capacity)} }

func completeText(item ItemResult) (string, bool) {
	if item.Truncated || item.Status != "ok" {
		return "", false
	}
	var text string
	if len(item.Ranges) == 1 && item.Ranges[0].Start == 1 && item.Ranges[0].End == item.TotalLines {
		text = item.Ranges[0].Text
	} else if len(item.Ranges) != 0 || item.TotalLines != 0 {
		return "", false
	}
	return text, len(text) <= DefaultBudget && Version([]byte(text)) == item.Version
}

func validKey(k Key, item ItemResult) bool {
	return k.Project != "" && k.RootIdentity != "" && k.PermScope != "" && k.RunID != "" && k.SessionID != "" && k.Path == item.Path && validPath(k.Path) && len(item.Version) == 64
}

// Record receives the actual delivered item, not the requested ranges. Omitted
// text and diffs are not new evidence of a complete baseline.
func (c *Cache) Record(k Key, item ItemResult, toolCallID string) {
	if !validKey(k, item) || toolCallID == "" || len(toolCallID) > 512 || (item.Status != "ok" && item.Status != "missing") || len(item.Ranges) > MaxFiles*MaxRanges {
		return
	}
	r := receipt{key: k, version: item.Version, source: Source{ToolCallID: toolCallID, Index: item.Index}}
	for _, s := range item.Ranges {
		if s.Start < 1 || s.End < s.Start || s.End > item.TotalLines || lineCount(s.Text) != s.End-s.Start+1 {
			return
		}
		r.source.Ranges = append(r.source.Ranges, Range{s.Start, s.End})
	}
	text, ok := completeText(item)
	if ok {
		r.baseline = strings.Clone(text)
		r.complete = true
	}
	if !ok && len(r.source.Ranges) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(func(old receipt) bool {
		return old.key == k && old.source.ToolCallID == toolCallID && old.source.Index == item.Index
	})
	c.entries.PushFront(r)
	if c.entries.Len() > c.capacity {
		c.entries.Remove(c.entries.Back())
	}
}

func (c *Cache) remove(match func(receipt) bool) {
	for e := c.entries.Front(); e != nil; {
		next := e.Next()
		if match(e.Value.(receipt)) {
			c.entries.Remove(e)
		}
		e = next
	}
}
func (c *Cache) InvalidatePath(workspace WorkspaceKey, path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(func(r receipt) bool { return r.key.WorkspaceKey == workspace && r.key.Path == path })
}

// InvalidateGeneration discards the named (old) context generation.
func (c *Cache) InvalidateGeneration(runID string, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(func(r receipt) bool { return r.key.RunID == runID && r.key.ContextGen == generation })
}
func (c *Cache) ClearRun(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(func(r receipt) bool { return r.key.RunID == runID })
}

func (c *Cache) retained(k Key, ids map[string]bool) []receipt {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []receipt
	var hits []*list.Element
	for e := c.entries.Front(); e != nil && len(out) < MaxFiles; e = e.Next() {
		r := e.Value.(receipt)
		if r.key == k && ids[r.source.ToolCallID] {
			out = append(out, r)
			hits = append(hits, e)
		}
	}
	for i := len(hits) - 1; i >= 0; i-- {
		c.entries.MoveToFront(hits[i])
	}
	return out
}

// Evaluate projects a fresh read using only host-confirmed context IDs. An
// ordinary "ok" item is the full-window fallback. Nil retained disables reuse.
func (c *Cache) Evaluate(k Key, current ItemResult, retained map[string]bool, force bool) ItemResult {
	if force || len(retained) == 0 || current.Status != "ok" || !validKey(k, current) {
		return current
	}
	entries := c.retained(k, retained)
	var covered []Range
	result := current
	for _, r := range entries {
		if r.version != current.Version {
			continue
		}
		source := r.source
		source.Ranges = append([]Range{}, source.Ranges...)
		result.Sources = append(result.Sources, source)
		covered = append(covered, source.Ranges...)
	}
	if len(result.Sources) > 0 {
		if len(current.Ranges) == 0 && current.TotalLines != 0 {
			return current
		}
		missing, overlap := subtract(current.Ranges, merge(covered))
		if !overlap && current.TotalLines != 0 {
			return current
		}
		result.Ranges = missing
		result.Status = "missing"
		if len(missing) == 0 {
			result.Status = "unchanged"
		}
		return result
	}
	text, ok := completeText(current)
	if !ok {
		return current
	}
	for _, r := range entries {
		if !r.complete {
			continue
		}
		result.Status = "delta"
		result.OldVersion = r.version
		result.Sources = []Source{{ToolCallID: r.source.ToolCallID, Index: r.source.Index, Ranges: append([]Range{}, r.source.Ranges...)}}
		result.Ranges = []TextRange{}
		result.Diff = unified(r.baseline, text)
		if len(result.Diff) < len(text) && encoded(result) < encoded(current) {
			return result
		}
		break
	}
	return current
}

func subtract(windows []TextRange, covered []Range) ([]TextRange, bool) {
	out := []TextRange{}
	overlap := false
	for _, w := range windows {
		start, text := w.Start, w.Text
		for _, r := range covered {
			if r[0] > w.End {
				break
			}
			if r[1] < start {
				continue
			}
			overlap = true
			if r[0] > start {
				out = append(out, TextRange{start, r[0] - 1, take(text, r[0]-start)})
			}
			end := min(r[1], w.End)
			text = text[len(take(text, end-start+1)):]
			start = end + 1
		}
		if start <= w.End {
			out = append(out, TextRange{start, w.End, text})
		}
	}
	return out, overlap
}

// A single common-prefix/suffix hunk keeps even adversarial diffs linear.
func unified(old, newText string) string {
	lines := func(s string) []string { return strings.SplitAfter(s, "\n")[:lineCount(s)] }
	a, b := lines(old), lines(newText)
	prefix := 0
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		prefix++
		a = a[1:]
		b = b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a = a[:len(a)-1]
		b = b[:len(b)-1]
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- old\n+++ new\n@@ -%d,%d +%d,%d @@\n", prefix+min(1, len(a)), len(a), prefix+min(1, len(b)), len(b))
	emit := func(sign byte, lines []string) {
		for _, line := range lines {
			out.WriteByte(sign)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	emit('-', a)
	emit('+', b)
	return out.String()
}

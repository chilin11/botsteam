package api

import (
	"net/http"
	"strings"
)

// mergeSave merges the editor's text with the file's current text. base must
// be exactly the text read at version, otherwise nothing is merged.
func mergeSave(base *string, version, mine, current string) (string, bool) {
	if base == nil || fileVersion([]byte(*base)) != version {
		return "", false
	}
	merged, ok := merge3(*base, mine, current)
	return merged, ok && len(merged) <= maxFileBytes
}

func writeSaveConflict(w http.ResponseWriter) {
	writeJSON(w, 409, map[string]any{"error": "file changed on the same lines; reload before saving", "conflict": true})
}

// writeSaved returns the merged text only when it differs from what was sent.
func writeSaved(w http.ResponseWriter, path, version, content string, merged bool) {
	out := map[string]any{"ok": true, "path": path, "version": version}
	if merged {
		out["merged"], out["content"] = true, content
	}
	writeJSON(w, 200, out)
}

// Three-way line merge for editor saves (idea from OpenDCAI/gugu local-files:
// the disk is the truth and an outside change is merged, not refused). When an
// Agent or another tool changed the file after the editor loaded it, changes
// that touch different lines are combined; edits to the same or adjacent lines
// are a conflict and nothing is written. The version CAS still guards the write.

// splitKeepLines keeps each line's terminator so CRLF and a missing final
// newline round-trip exactly.
func splitKeepLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")[:strings.Count(s, "\n")+boolInt(!strings.HasSuffix(s, "\n"))]
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// mergeHunk replaces base[start:end] with lines.
type mergeHunk struct {
	start, end int
	lines      []string
}

func mergeHunks(ops []editOp, next []string) []mergeHunk {
	var out []mergeHunk
	var cur *mergeHunk
	for _, op := range ops {
		switch op.kind {
		case ' ':
			if cur != nil {
				out = append(out, *cur)
				cur = nil
			}
		case '-':
			if cur == nil {
				cur = &mergeHunk{start: op.a, end: op.a}
			}
			cur.end = op.a + 1
		case '+':
			if cur == nil {
				cur = &mergeHunk{start: op.a, end: op.a}
			}
			cur.lines = append(cur.lines, next[op.b])
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func applyHunks(base []string, start, end int, hunks []mergeHunk) []string {
	out := []string{}
	at := start
	for _, h := range hunks {
		out = append(out, base[at:h.start]...)
		out = append(out, h.lines...)
		at = h.end
	}
	return append(out, base[at:end]...)
}

func sameLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// merge3 returns the merged text, or ok=false on a conflict or beyond the
// bounded diff limits.
func merge3(base, ours, theirs string) (string, bool) {
	if ours == theirs || theirs == base {
		return ours, true
	}
	if ours == base {
		return theirs, true
	}
	b, o, t := splitKeepLines(base), splitKeepLines(ours), splitKeepLines(theirs)
	opsO, ok := myers(b, o)
	if !ok {
		return "", false
	}
	opsT, ok := myers(b, t)
	if !ok {
		return "", false
	}
	ho, ht := mergeHunks(opsO, o), mergeHunks(opsT, t)
	var out []string
	pos, i, j := 0, 0, 0
	for i < len(ho) || j < len(ht) {
		var first mergeHunk
		if j >= len(ht) || (i < len(ho) && ho[i].start <= ht[j].start) {
			first = ho[i]
		} else {
			first = ht[j]
		}
		gs, ge := first.start, first.end
		var gotO, gotT []mergeHunk
		// Grow the group while any hunk overlaps or touches it (git's rule:
		// adjacent edits from both sides are a conflict).
		for {
			if i < len(ho) && ho[i].start <= ge && ho[i].start >= gs {
				gotO = append(gotO, ho[i])
				ge = max(ge, ho[i].end)
				i++
				continue
			}
			if j < len(ht) && ht[j].start <= ge && ht[j].start >= gs {
				gotT = append(gotT, ht[j])
				ge = max(ge, ht[j].end)
				j++
				continue
			}
			break
		}
		out = append(out, b[pos:gs]...)
		switch {
		case len(gotT) == 0:
			out = append(out, applyHunks(b, gs, ge, gotO)...)
		case len(gotO) == 0:
			out = append(out, applyHunks(b, gs, ge, gotT)...)
		default:
			mine, other := applyHunks(b, gs, ge, gotO), applyHunks(b, gs, ge, gotT)
			if !sameLines(mine, other) {
				return "", false
			}
			out = append(out, mine...)
		}
		pos = ge
	}
	out = append(out, b[pos:]...)
	return strings.Join(out, ""), true
}

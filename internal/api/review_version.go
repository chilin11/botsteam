package api

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
)

func reviewDigest(baseline, path string, records any) string {
	raw, err := json.Marshal([]any{baseline, path, records})
	if err != nil {
		return ""
	}
	return fileVersion(raw)
}

func snapshotReviewVersion(c gitref.ReviewChange, sizes map[string]int64) string {
	if permissions.ClassifyPath(c.Path) != permissions.PathNormal || privatePath.MatchString(c.Path) || (!c.Before.Exists && !c.After.Exists) {
		return ""
	}
	for _, b := range []gitref.ReviewBlob{c.Before, c.After} {
		if !b.Exists {
			if b.Mode != "000000" || b.OID != strings.Repeat("0", 40) {
				return ""
			}
			continue
		}
		size, ok := sizes[b.OID]
		if !ok || size < 0 || size > maxFileBytes || (b.Mode != "100644" && b.Mode != "100755") {
			return ""
		}
	}
	return reviewDigest("turn_snapshot", c.Path, [2]gitref.ReviewBlob{c.Before, c.After})
}

type reviewWrite struct {
	ID                  int64
	RunID, TaskID, Tool string
	At                  time.Time
	Added, Removed      int
}

type reviewReceipt struct {
	Seq    int64
	Digest string
}

// Match the same task/path scope as review/file, including receipts without a
// corresponding tool end. A missing or ambiguous journal is not a version.
func (s *Server) patchReviewVersions(ctx context.Context, tasks []core.Task, files map[string]*reviewFile, writes map[string][]reviewWrite) {
	const maxLookupKeys = 1 << 15 // bound the task × path lookup even for incomplete turns
	if len(tasks) == 0 || len(writes) > maxLookupKeys/len(tasks) {
		return
	}
	paths := map[string]string{}
	var keys []string
	for path, events := range writes {
		f := files[path]
		if !f.StatsKnown || f.Truncated || len(events) > patchPage || permissions.ClassifyPath(path) != permissions.PathNormal || privatePath.MatchString(path) {
			continue
		}
		for _, task := range tasks {
			key := patchKey(task.ProjectID, task.ID, path)
			paths[key] = path
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return
	}
	s.turnPatchMu.Lock()
	defer s.turnPatchMu.Unlock()
	db, err := s.patchJournal(false)
	if err != nil {
		return
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT lookup,seq,at,receipt FROM receipts WHERE lookup IN (SELECT value FROM json_each(?)) ORDER BY seq`, string(encoded))
	if err != nil {
		return
	}
	defer rows.Close()
	receipts := map[string][]reviewReceipt{}
	invalid := map[string]bool{}
	now := time.Now()
	for rows.Next() {
		var key string
		var seq, at int64
		var raw []byte
		if rows.Scan(&key, &seq, &at, &raw) != nil {
			return
		}
		path := paths[key]
		i := len(receipts[path])
		events := writes[path]
		if invalid[path] || i >= len(events) || seq <= 0 || len(raw) > 12<<10 {
			invalid[path] = true
			continue
		}
		e := events[i]
		var p turnPatch
		if key != patchKey(tasks[0].ProjectID, e.TaskID, path) || json.Unmarshal(raw, &p) != nil ||
			p.At.Unix() != at || !receiptMatchesWrite(p, e, now) {
			invalid[path] = true
			continue
		}
		receipts[path] = append(receipts[path], reviewReceipt{seq, fileVersion(raw)})
	}
	if rows.Err() != nil {
		return
	}
	for path, versions := range receipts {
		if !invalid[path] && len(versions) == len(writes[path]) {
			files[path].ReviewVersion = reviewDigest("write_patch", path, []any{writes[path], versions})
		}
	}
}

func receiptMatchesWrite(p turnPatch, e reviewWrite, now time.Time) bool {
	if e.ID <= 0 || e.RunID == "" || e.At.After(now) || p.At.After(e.At) || now.Sub(p.At) >= patchTTL {
		return false
	}
	if p.TaskID != e.TaskID || p.Tool != e.Tool || p.Source != "" || p.Reason != "" {
		return false
	}
	for _, line := range p.Lines {
		if line.Number <= 0 {
			return false
		}
		switch line.Kind {
		case "+":
			e.Added--
		case "-":
			e.Removed--
		default:
			return false
		}
	}
	return e.Added == 0 && e.Removed == 0
}

package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
)

// Compaction can mutate JSONL before its RPC response. Preserve a digest of
// the exact pre-command history; a shorter, still parseable prefix is not safe.
type compactBaseline struct {
	size   int64
	digest string
}

func (plan sessionPlan) beforeCompact() *compactBaseline {
	f, header, end := plan.piHistory()
	if f == nil {
		return nil
	}
	defer f.Close()
	if plan.marker.SessionID != plan.id || plan.marker.TaskID == "" || plan.marker.ACPSessionID != "" {
		return nil
	}
	if w := plan.marker.PiWitness; w != nil && (w.TaskID != plan.marker.TaskID || !w.matches(f, header, end)) {
		return nil
	}
	digest := piHistoryDigest(f, header, end-header)
	if digest == "" {
		return nil
	}
	return &compactBaseline{size: end - header, digest: digest}
}

func (base *compactBaseline) verifiedHistory(plan sessionPlan) string {
	f, header, end := plan.piHistory()
	if f == nil {
		return ""
	}
	defer f.Close()
	if end-header < base.size || piHistoryDigest(f, header, base.size) != base.digest {
		return ""
	}
	if end-header == base.size {
		return base.digest
	}
	if !completeCompactionAppend(f, header, header+base.size, end) {
		return ""
	}
	return piHistoryDigest(f, header, end-header)
}

// A lost reply can leave exactly one complete compaction entry. It must
// extend the existing branch and retain an actual ancestor, not a new turn.
func completeCompactionAppend(f *os.File, header, offset, end int64) bool {
	if end-offset > 16<<20 {
		return false
	}
	line, err := io.ReadAll(io.NewSectionReader(f, offset, end-offset))
	if err != nil || len(line) == 0 || line[len(line)-1] != '\n' || bytes.Count(line, []byte{'\n'}) != 1 {
		return false
	}
	var entry struct {
		Type, ID, ParentID, FirstKeptEntryID, Summary string
		TokensBefore                                  *int
		Timestamp                                     time.Time
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "compaction" || entry.ID == "" || entry.ParentID == "" || entry.FirstKeptEntryID == "" || strings.TrimSpace(entry.Summary) == "" || entry.TokensBefore == nil || *entry.TokensBefore < 0 || entry.Timestamp.IsZero() {
		return false
	}
	reader := bufio.NewReader(io.NewSectionReader(f, header, offset-header))
	parents := make(map[string]string)
	last := ""
	for {
		row, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(row) != 0 {
				return false
			}
			break
		}
		var prior struct{ ID, ParentID string }
		if err != nil || json.Unmarshal(row, &prior) != nil || prior.ID == "" || prior.ID == entry.ID {
			return false
		}
		if _, exists := parents[prior.ID]; exists {
			return false
		}
		if _, exists := parents[prior.ParentID]; prior.ParentID != "" && !exists {
			return false
		}
		parents[prior.ID] = prior.ParentID
		last = prior.ID
	}
	if last != entry.ParentID {
		return false
	}
	for id := last; id != ""; id = parents[id] {
		if id == entry.FirstKeptEntryID {
			return true
		}
	}
	return false
}

package store

import (
	"context"
	"sort"
	"strings"

	"botsteam/internal/core"
)

// SimilarMemory is an existing memory visible to a task that overlaps a
// proposed one. Duplicate means it states nearly the same thing; otherwise it
// is related (same subject, possibly superseded or contradicted).
type SimilarMemory struct {
	Memory     core.MemoryEntry
	Duplicate  bool
	Similarity float64
}

// Thresholds on token-set overlap (the same tokens as recall). A near
// duplicate needs both a near-identical title and largely shared content.
const (
	duplicateTitleOverlap   = 0.7
	duplicateContentOverlap = 0.7
	relatedTitleOverlap     = 0.34
	relatedContentOverlap   = 0.5
)

// SimilarTaskMemories compares a proposed memory with the active memories the
// task's Bot can already see (taskMemoryScopeSQL), at write time, so a Bot can
// update an existing record instead of keeping two that drift or contradict.
func (s *Store) SimilarTaskMemories(ctx context.Context, projectID, employeeID, taskID, title, content string, limit int) ([]SimilarMemory, error) {
	titleTokens, contentTokens := memoryQueryTokens(title), memoryQueryTokens(content)
	if len(titleTokens) == 0 {
		return nil, nil
	}
	if _, err := s.memoryTask(ctx, projectID, employeeID, taskID); err != nil {
		return nil, err
	}
	args := scopeArgs(projectID, employeeID, taskID)
	terms := []string{}
	for token := range titleTokens {
		if len(terms) >= 64 {
			break
		}
		terms = append(terms, "instr(search_text,?)>0")
		args = append(args, token)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE verification IN ('validated','recorded') AND (`+taskMemoryScopeSQL+`) AND (`+strings.Join(terms, " OR ")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	key := ContentKey(content)
	out := []SimilarMemory{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		if !runtimeMemoryTextSafe(m) || ContentKey(m.Content) == key {
			continue // exact duplicates are already idempotent in SaveMemory
		}
		titleOverlap := jaccard(titleTokens, memoryQueryTokens(m.Title))
		contentOverlap := containment(contentTokens, memoryQueryTokens(m.Content))
		duplicate := titleOverlap >= duplicateTitleOverlap && contentOverlap >= duplicateContentOverlap
		if !duplicate && titleOverlap < relatedTitleOverlap && (contentOverlap < relatedContentOverlap || len(contentTokens) < 5) {
			continue
		}
		out = append(out, SimilarMemory{Memory: *m, Duplicate: duplicate, Similarity: titleOverlap + contentOverlap})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Duplicate != out[j].Duplicate {
			return out[i].Duplicate
		}
		if out[i].Similarity != out[j].Similarity {
			return out[i].Similarity > out[j].Similarity
		}
		return out[i].Memory.ID < out[j].Memory.ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for token := range a {
		if _, ok := b[token]; ok {
			shared++
		}
	}
	return float64(shared) / float64(len(a)+len(b)-shared)
}

// containment: shared tokens over the smaller set, so a shorter restatement
// of a longer record still counts as overlapping.
func containment(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for token := range a {
		if _, ok := b[token]; ok {
			shared++
		}
	}
	return float64(shared) / float64(min(len(a), len(b)))
}

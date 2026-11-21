package engine

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const (
	semanticTimeout = time.Second
	semanticBatch   = 16
	semanticCache   = 1024
	semanticTextMax = 1500
)

type memoryEmbedder func(context.Context, []string) ([][]float32, error)

// MemorySemantic is a bounded, opt-in E5 retrieval lane. The encoder identity
// and input template are frozen for its process lifetime; cache keys represent
// only the current memory revision, never authority or trust.
type MemorySemantic struct {
	embed      memoryEmbedder
	minScore   float64
	slot       chan struct{}
	cache      map[memoryReference][]float32 // only touched while holding slot
	retryAfter time.Time
}

func newMemorySemantic(embed memoryEmbedder, threshold float64) *MemorySemantic {
	return &MemorySemantic{embed: embed, minScore: threshold, slot: make(chan struct{}, 1), cache: make(map[memoryReference][]float32)}
}

func (e *Engine) hybridMemory(ctx context.Context, t *core.Task, query string, lexical []core.MemoryEntry) ([]core.MemoryEntry, error) {
	s := e.opts.MemorySemantic
	if s == nil || !store.AllowsSemanticMemoryQuery(query) || strongMemoryMatch(lexical, query) {
		return lexical, nil
	}
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	default:
		return lexical, nil
	}
	if time.Now().Before(s.retryAfter) {
		return lexical, nil
	}
	work, cancel := context.WithTimeout(ctx, semanticTimeout)
	defer cancel()
	candidates, err := e.store.SemanticMemoryCandidates(work, t)
	if err != nil || len(candidates) == 0 {
		return lexical, nil
	}
	ranked := s.rank(work, strings.TrimSpace(query), candidates)
	// A revision may have been revoked while the encoder was working. Even
	// fallback lexical results are refreshed instead of sending old text.
	lexical, err = e.store.SearchTaskMemories(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, query, 100)
	if err != nil || work.Err() != nil || len(ranked) == 0 || strongMemoryMatch(lexical, query) {
		return lexical, err
	}
	seen := make(map[string]bool, len(lexical))
	for _, row := range lexical {
		seen[row.ID] = true
	}
	var semantic []core.MemoryEntry
	for _, m := range ranked {
		if seen[m.ID] || work.Err() != nil {
			continue
		}
		current, err := e.store.ReadTaskMemory(work, t.ProjectID, t.AssignedEmployeeID, t.ID, m.ID, m.Revision)
		if err != nil {
			continue
		}
		current.Retrieval = &core.MemoryMatch{Method: "semantic"}
		semantic = append(semantic, *current)
		if len(semantic) == 2 {
			break
		}
	}
	if len(semantic) == 0 || work.Err() != nil {
		return lexical, nil
	}
	if len(lexical) == 0 {
		return semantic, nil
	}
	out := append([]core.MemoryEntry{lexical[0]}, semantic...)
	return append(out, lexical[1:]...), nil
}

func strongMemoryMatch(rows []core.MemoryEntry, query string) bool {
	for _, row := range rows {
		if store.StrongMemoryLiteral(row, query) {
			return true
		}
	}
	return false
}

func semanticPassage(m core.MemoryEntry) string {
	text := m.Title
	if len(m.Aliases) != 0 {
		text += "\n" + strings.Join(m.Aliases, "\n")
	}
	// Never hand an embedding the first half of a condition or negation.
	// Very long records are discoverable by their title/aliases instead.
	if len(text)+1+len(m.Content) <= semanticTextMax {
		text += "\n" + m.Content
	}
	return "passage: " + strings.Join(strings.Fields(text), " ")
}

// DefaultMemorySemanticFloor and the relative margin are calibrated for the
// experimental E5 lane. Cosine scores are not probabilities or permissions.
const DefaultMemorySemanticFloor = 0.855
const semanticMedianMargin = 0.035

func (s *MemorySemantic) rank(ctx context.Context, query string, candidates []core.MemoryEntry) []core.MemoryEntry {
	var missing []core.MemoryEntry
	visible := make(map[memoryReference]bool, len(candidates))
	for _, m := range candidates {
		ref := memoryReference{m.ID, m.Revision}
		visible[ref] = true
		if _, ok := s.cache[ref]; !ok {
			missing = append(missing, m)
		}
	}
	var q []float32
	for len(missing) > 0 || q == nil {
		if ctx.Err() != nil {
			return nil
		}
		inputs := make([]string, 0, semanticBatch)
		if q == nil {
			inputs = append(inputs, "query: "+strings.Join(strings.Fields(query), " "))
		}
		n := min(len(missing), semanticBatch-len(inputs))
		for _, m := range missing[:n] {
			inputs = append(inputs, semanticPassage(m))
		}
		vectors, err := s.embed(ctx, inputs)
		if err != nil || len(vectors) != len(inputs) {
			if ctx.Err() == nil {
				s.retryAfter = time.Now().Add(5 * time.Second)
			}
			return nil
		}
		if !normalizeMemoryVectors(vectors, q) {
			return nil
		}
		if q == nil {
			q, vectors = vectors[0], vectors[1:]
		}
		for i, m := range missing[:n] {
			if len(s.cache) >= semanticCache {
				for key := range s.cache {
					if visible[key] {
						continue
					}
					delete(s.cache, key)
					break
				}
			}
			s.cache[memoryReference{m.ID, m.Revision}] = vectors[i]
		}
		missing = missing[n:]
	}
	type match struct {
		m     core.MemoryEntry
		score float64
	}
	var matches []match
	for _, m := range candidates {
		v := s.cache[memoryReference{m.ID, m.Revision}]
		if len(v) != len(q) {
			// If a server has been reconfigured under the same alias, never
			// mix returned vectors of different dimensions.
			if len(v) != 0 {
				clear(s.cache)
			}
			return nil
		}
		var score float64
		for i, x := range v {
			score += float64(x) * float64(q[i])
		}
		matches = append(matches, match{m, score})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].m.ID < matches[j].m.ID
	})
	floor := s.minScore
	if n := len(matches); n >= 5 {
		// E5 assigns surprisingly high scores to unrelated pairs. Demand
		// separation from the visible set as well as an absolute floor.
		median := (matches[(n-1)/2].score + matches[n/2].score) / 2
		floor = max(floor, median+semanticMedianMargin)
	}
	out := make([]core.MemoryEntry, 0, len(matches))
	for _, m := range matches {
		if m.score < floor {
			break
		}
		out = append(out, m.m)
	}
	return out
}

func normalizeMemoryVectors(vectors [][]float32, reference []float32) bool {
	dim := len(reference)
	if dim == 0 {
		dim = len(vectors[0])
	}
	if dim < 2 || dim > 4096 {
		return false
	}
	for i, v := range vectors {
		if len(v) != dim {
			return false
		}
		var norm float64
		for _, x := range v {
			norm += float64(x) * float64(x)
		}
		if norm <= 0 || math.IsInf(norm, 0) || math.IsNaN(norm) {
			return false
		}
		unit := make([]float32, dim)
		length := math.Sqrt(norm)
		for j, x := range v {
			unit[j] = float32(float64(x) / length)
		}
		vectors[i] = unit
	}
	return true
}

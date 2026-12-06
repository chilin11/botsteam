package acp

import (
	"encoding/binary"
	"errors"
	"strconv"
	"sync"

	"botsteam/internal/piruntime"
)

// agy records every model generation with its token usage in this session's
// local database (gen_metadata). Read-only, this session's file only; the field
// layout follows T3 Code's antigravityUsageReader and was checked against real
// 1.5.18/1.5.20 databases:
//
//	gen_metadata.data = {1: generation}
//	generation        = {4: usage, 17: [{2: retry usage}], 9: {10: context window}}
//	usage             = {2: uncached input, 3: output, 4: cache write, 5: cache read,
//	                     9: thinking, 10: visible output, 11/12/7: response IDs}
//	context window    = {1: estimated tokens in context, 4: max context tokens}
//
// Unknown or malformed rows contribute nothing; they are never guessed.

// pbScan calls fn for each top-level field. It reports false on malformed wire data.
func pbScan(data []byte, fn func(field, wire, value uint64, raw []byte)) bool {
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 {
			return false
		}
		data = data[n:]
		field, wire := tag>>3, tag&7
		switch wire {
		case 0:
			v, n := binary.Uvarint(data)
			if n <= 0 {
				return false
			}
			fn(field, wire, v, nil)
			data = data[n:]
		case 1, 5:
			size := 8
			if wire == 5 {
				size = 4
			}
			if len(data) < size {
				return false
			}
			data = data[size:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) {
				return false
			}
			fn(field, wire, 0, data[n:n+int(size)])
			data = data[n+int(size):]
		default:
			return false
		}
	}
	return true
}

// pbMessage collects the first varint and every bytes value per field.
type pbMessage struct {
	ints  map[uint64]uint64
	bytes map[uint64][][]byte
}

func pbParse(data []byte) (pbMessage, bool) {
	m := pbMessage{ints: map[uint64]uint64{}, bytes: map[uint64][][]byte{}}
	ok := pbScan(data, func(field, wire, value uint64, raw []byte) {
		if wire == 0 {
			if _, seen := m.ints[field]; !seen {
				m.ints[field] = value
			}
		} else if raw != nil {
			m.bytes[field] = append(m.bytes[field], raw)
		}
	})
	return m, ok
}

func (m pbMessage) first(field uint64) []byte {
	if v := m.bytes[field]; len(v) > 0 {
		return v[0]
	}
	return nil
}

// small keeps a counter within a sane per-generation bound.
func small(v uint64) (int, bool) {
	if v > 1<<34 {
		return 0, false
	}
	return int(v), true
}

type genUsage struct {
	key                                  string
	input, output, cacheRead, cacheWrite int
}

type genRecord struct {
	usages           []genUsage
	ctxUsed, ctxSize int // zero when agy did not report its context window
}

func parseGeneration(row int64, data []byte) (genRecord, bool) {
	var rec genRecord
	root, ok := pbParse(data)
	if !ok {
		return rec, false
	}
	gen, ok := pbParse(root.first(1))
	if !ok || root.first(1) == nil {
		return rec, false
	}
	usage := func(raw []byte, index int) bool {
		u, ok := pbParse(raw)
		if !ok {
			return false
		}
		var g genUsage
		var okIn, okOut, okRead, okWrite, okThink, okVisible bool
		var think, visible int
		g.input, okIn = small(u.ints[2])
		g.output, okOut = small(u.ints[3])
		g.cacheWrite, okWrite = small(u.ints[4])
		g.cacheRead, okRead = small(u.ints[5])
		think, okThink = small(u.ints[9])
		visible, okVisible = small(u.ints[10])
		if !(okIn && okOut && okRead && okWrite && okThink && okVisible) {
			return false
		}
		g.output = max(g.output, think+visible)
		if g.input+g.output+g.cacheRead+g.cacheWrite == 0 {
			return true
		}
		for _, field := range []uint64{11, 12, 7} {
			if id := u.first(field); len(id) > 0 && len(id) <= 256 {
				g.key = strconv.FormatUint(field, 10) + ":" + string(id)
				break
			}
		}
		if g.key == "" {
			g.key = "row:" + strconv.FormatInt(row, 10) + ":" + strconv.Itoa(index)
		}
		rec.usages = append(rec.usages, g)
		return true
	}
	if raw := gen.first(4); raw != nil && !usage(raw, 0) {
		return rec, false
	}
	for i, retry := range gen.bytes[17] {
		r, ok := pbParse(retry)
		if !ok {
			return rec, false
		}
		if raw := r.first(2); raw != nil && !usage(raw, i+1) {
			return rec, false
		}
	}
	if meta, ok := pbParse(gen.first(9)); ok {
		if window, ok := pbParse(meta.first(10)); ok {
			used, okUsed := small(window.ints[1])
			size, okSize := small(window.ints[4])
			if okUsed && okSize && size > 0 && used <= 4*size {
				rec.ctxUsed, rec.ctxSize = used, size
			}
		}
	}
	return rec, true
}

// sessionUsage accumulates this session's generations incrementally. Rows can
// be written before their usage is final, so a short tail is re-read and every
// usage is counted once, with its latest values, by its response ID.
type sessionUsage struct {
	mu      sync.Mutex
	path    string
	cursor  int64
	seen    map[string]genUsage
	tokens  piruntime.TokenCounts
	ctxUsed int
	ctxSize int
}

const (
	usageTailRows  = 4
	usageBatchRows = 32
)

var (
	errUsageUnreadable = errors.New("Antigravity usage could not be read for this session")
	errNoUsageRecords  = errors.New("Antigravity has no usage records for this session")
)

func (s *sessionUsage) read(path, sessionID string) (*piruntime.SessionStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != path { // another session file: start over
		s.path, s.cursor, s.seen = path, -1, map[string]genUsage{} // agy's first row is 0
		s.tokens, s.ctxUsed, s.ctxSize = piruntime.TokenCounts{}, 0, 0
	}
	db, ok := openSteps(path)
	if !ok {
		return nil, errUsageUnreadable
	}
	defer db.Close()
	var hasTable int
	if db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='gen_metadata'`).Scan(&hasTable) != nil {
		return nil, errUsageUnreadable
	}
	if hasTable != 1 {
		return nil, errNoUsageRecords
	}
	from := s.cursor - usageTailRows
	// Read in bounded batches while streaming one row at a time: avoids
	// per-row SQL round-trips on long sessions without buffering whole prompts
	// or holding a long SQLite read transaction.
	for {
		rows, err := db.Query(`SELECT rowid, data FROM gen_metadata WHERE rowid > ? ORDER BY rowid LIMIT ?`, from, usageBatchRows)
		if err != nil {
			break // transient read error: keep what we have
		}
		count := 0
		scanFailed := false
		for rows.Next() {
			var row int64
			var data []byte
			if err := rows.Scan(&row, &data); err != nil {
				scanFailed = true
				break
			}
			count++
			from = row
			rec, ok := parseGeneration(row, data)
			if !ok {
				continue
			}
			for _, u := range rec.usages {
				// Replace, not add: a tail row re-read later may carry final counts.
				old := s.seen[u.key]
				s.seen[u.key] = u
				s.tokens.Input += u.input - old.input
				s.tokens.Output += u.output - old.output
				s.tokens.CacheRead += u.cacheRead - old.cacheRead
				s.tokens.CacheWrite += u.cacheWrite - old.cacheWrite
			}
			if rec.ctxSize > 0 && row >= s.cursor {
				s.ctxUsed, s.ctxSize = rec.ctxUsed, rec.ctxSize
			}
			s.cursor = max(s.cursor, row)
		}
		iterErr := rows.Err()
		_ = rows.Close()
		if scanFailed || iterErr != nil || count < usageBatchRows {
			break
		}
	}
	t := s.tokens
	t.Total = t.Input + t.Output + t.CacheRead + t.CacheWrite
	stats := &piruntime.SessionStats{SessionID: sessionID, Tokens: t}
	if s.ctxSize > 0 {
		used := s.ctxUsed
		percent := float64(used) * 100 / float64(s.ctxSize)
		stats.ContextUsage = &piruntime.ContextUsage{Tokens: &used, ContextWindow: s.ctxSize, Percent: &percent}
	}
	return stats, nil
}

// sessionStats answers Pi's get_session_stats for this bridge's native session.
// Only a brand-new session that has not been prompted yet is zero without
// records; otherwise missing records stay unknown, never a made-up zero.
func (b *bridge) sessionStats() (*piruntime.SessionStats, error) {
	b.mu.Lock()
	prompted := b.prompted
	b.mu.Unlock()
	err := errNoUsageRecords
	if path := b.m.sessionDB(b.sessionID); path != "" {
		var stats *piruntime.SessionStats
		if stats, err = b.usage.read(path, b.sessionID); err == nil {
			return stats, nil
		}
	}
	if errors.Is(err, errNoUsageRecords) && !b.resumed && !prompted && b.sessionID != "" {
		return &piruntime.SessionStats{SessionID: b.sessionID}, nil
	}
	return nil, errUsageUnreadable
}

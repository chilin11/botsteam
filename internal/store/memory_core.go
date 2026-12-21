package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"

	"botsteam/internal/core"
)

// CoreMemoryKind marks a user-confirmed project fact that every Bot of the
// project receives without retrieval (cf. Letta's always-visible memory
// blocks): source location, build commands, key conventions.
const CoreMemoryKind = "core"

// MaxCoreMemories bounds the always-provided block; the engine also budgets bytes.
const MaxCoreMemories = 8

// CoreProjectMemories lists the project's active core facts. Only validated
// (user-authored or user-confirmed) project memories qualify; a Bot record
// labelled "core" stays an ordinary memory until the user confirms it.
func (s *Store) CoreProjectMemories(ctx context.Context, projectID string) ([]core.MemoryEntry, error) {
	if projectID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE scope='project' AND project_id=? AND kind=? AND verification='validated' ORDER BY created_at, id`, projectID, CoreMemoryKind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.MemoryEntry{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		if runtimeMemoryTextSafe(m) {
			out = append(out, *m)
		}
	}
	return out, rows.Err()
}

func summaryView(m core.MemoryEntry) core.MemorySummaryView {
	text, source := EffectiveMemorySummary(m)
	return core.MemorySummaryView{EffectiveSummary: text, SummarySource: source}
}

// A label-only endpoint must not echo a whole opaque identifier as if it
// were prose. An authored summary or a configured conclusion tier is explicit.
func labelSummaryView(m core.MemoryEntry) core.MemorySummaryView {
	v := summaryView(m)
	if m.PinTier != core.MemoryPinSummary && v.SummarySource == "content_excerpt" && v.EffectiveSummary == m.Content && strings.IndexFunc(m.Content, func(r rune) bool {
		return r > unicode.MaxASCII || unicode.IsSpace(r) || strings.ContainsRune(".?!;", r)
	}) < 0 {
		return core.MemorySummaryView{}
	}
	return v
}

// MarkMemoryHelpful records the user's "useful" feedback on an active memory
// visible from projectID. It changes neither revision nor trust status.
func (s *Store) MarkMemoryHelpful(ctx context.Context, id, projectID string) (*core.MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE memories SET helpful_count=helpful_count+1 WHERE id=? AND verification IN ('validated','recorded') AND (scope IN ('global','employee') OR project_id=?)`, id, projectID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrMemoryNotFound
	}
	m, err := scanMemory(s.db.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	return m, err
}

var ErrCoreLimit = errors.New("project core memory limit reached")

func activeCore(row *core.MemoryEntry) bool {
	return row != nil && row.Scope == core.ScopeProject && row.Kind == CoreMemoryKind && row.Verification == core.VerificationValidated
}

// Called after archiving a replacement in the same transaction, so a swap
// requires no extra slot. Never evict legacy rows above the limit.
func checkCoreCapacity(ctx context.Context, tx *sql.Tx, m, old *core.MemoryEntry) error {
	if !activeCore(m) || activeCore(old) && old.ProjectID == m.ProjectID {
		return nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE project_id=? AND scope='project' AND kind=? AND verification='validated'`, m.ProjectID, CoreMemoryKind).Scan(&count); err != nil {
		return err
	}
	if count >= MaxCoreMemories {
		return ErrCoreLimit
	}
	return nil
}

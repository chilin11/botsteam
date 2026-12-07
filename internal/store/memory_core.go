package store

import (
	"context"
	"database/sql"
	"errors"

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
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE scope='project' AND project_id=? AND kind=? AND verification='validated' ORDER BY created_at, id LIMIT ?`, projectID, CoreMemoryKind, MaxCoreMemories)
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

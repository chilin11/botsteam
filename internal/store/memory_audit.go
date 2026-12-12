package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"botsteam/internal/core"
)

type MemoryPinState struct {
	ID           string
	Revision     int
	Verification core.VerificationStatus
}

// AuditTaskMemoryPins checks the owner and scope in the same SQLite snapshot.
// Unknown and inaccessible IDs are both absent; no bodies are read.
func (s *Store) AuditTaskMemoryPins(ctx context.Context, projectID, employeeID, taskID string, ids []string) (map[string]MemoryPinState, error) {
	if len(ids) > 128 {
		return nil, errors.New("too many memory pins")
	}
	out := make(map[string]MemoryPinState, len(ids))
	if len(ids) == 0 || projectID == "" || employeeID == "" || taskID == "" {
		return out, nil
	}
	seen := make(map[string]bool, len(ids))
	args := append([]any{taskID, projectID, employeeID}, scopeArgs(projectID, employeeID, taskID)...)
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			args = append(args, id)
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,revision,verification FROM memories WHERE
 EXISTS (SELECT 1 FROM tasks WHERE id=? AND project_id=? AND assigned_employee_id=?)
 AND (`+taskMemoryScopeSQL+`) AND id IN (?`+strings.Repeat(",?", len(seen)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var pin MemoryPinState
		if err := rows.Scan(&pin.ID, &pin.Revision, &pin.Verification); err != nil {
			return nil, err
		}
		out[pin.ID] = pin
	}
	return out, rows.Err()
}

// GetTaskMemory audits an exact reference, including revoked rows. A missing or
// unauthorized ID is indistinguishable; callers must not emit revoked bodies.
func (s *Store) GetTaskMemory(ctx context.Context, projectID, employeeID, taskID, id string) (*core.MemoryEntry, error) {
	t, err := s.GetTaskIdentity(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t == nil || projectID == "" || employeeID == "" || t.ProjectID != projectID || t.AssignedEmployeeID != employeeID {
		return nil, ErrMemoryNotFound
	}
	m, err := scanMemory(s.db.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND (`+taskMemoryScopeSQL+`)`, append([]any{id}, scopeArgs(projectID, employeeID, taskID)...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	return m, err
}

// ReadTaskMemory gives the current authorized revision only. An inactive or
// unsafe legacy row is indistinguishable from an unknown or out-of-scope ID.
func (s *Store) ReadTaskMemory(ctx context.Context, projectID, employeeID, taskID, id string, revision int) (*core.MemoryEntry, error) {
	m, err := s.GetTaskMemory(ctx, projectID, employeeID, taskID, id)
	if err != nil {
		return nil, err
	}
	if (m.Verification != core.VerificationRecorded && m.Verification != core.VerificationValidated) || !runtimeMemoryTextSafe(m) {
		return nil, ErrMemoryNotFound
	}
	if m.Revision != revision {
		return nil, ErrMemoryConflict
	}
	return m, nil
}

// The metadata is finalized immediately before the first actual prompt. No raw
// memory or prompt body is copied to run/activity metadata.
func (s *Store) UpdateRunInput(ctx context.Context, id, input string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.db.ExecContext(ctx, `UPDATE runs SET input_prompt=? WHERE id=? AND status IN ('starting','running')`, input, id)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("run input no longer mutable")
	}
	return nil
}

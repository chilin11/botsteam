package store

import (
	"context"
	"database/sql"
	"errors"

	"botsteam/internal/core"
)

// GetTaskMemory audits an exact reference, including revoked rows. A missing or
// unauthorized ID is indistinguishable; callers must not emit revoked bodies.
func (s *Store) GetTaskMemory(ctx context.Context, projectID, employeeID, taskID, id string) (*core.MemoryEntry, error) {
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t == nil || projectID == "" || employeeID == "" || t.ProjectID != projectID || t.AssignedEmployeeID != employeeID {
		return nil, ErrMemoryNotFound
	}
	m, err := scanMemory(s.db.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND (scope='global' OR (scope='employee' AND employee_id=?) OR (project_id=? AND (scope='project' OR (scope='task' AND task_id=?))))`, id, employeeID, projectID, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	return m, err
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

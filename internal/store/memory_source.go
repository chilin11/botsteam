package store

import (
	"context"
	"database/sql"
	"errors"

	"botsteam/internal/core"
)

// A source task may move when a directoryless chat attaches. Existing employee
// provenance stays where it was learned; this does not permit a new spoofed source.
func checkMemorySourceProjectTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry, taskID, project string) error {
	if project == m.ProjectID {
		return nil
	}
	var n int
	if m.ID != "" && m.Scope == core.ScopeEmployee && m.TaskID == "" && taskID == m.SourceTaskID {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE id=? AND scope='employee' AND project_id=? AND employee_id=? AND source_task_id=?`, m.ID, m.ProjectID, m.EmployeeID, taskID).Scan(&n); err != nil {
			return err
		}
	}
	if n != 1 {
		return errors.New("memory task belongs to another project")
	}
	return nil
}

// History deletion intentionally preserves employee experience. Only an exact
// existing owner (or CAS replacement of it) may retain an unavailable source.
func retainedMemorySourceTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry, sourceTask string) bool {
	if m.Scope != core.ScopeEmployee {
		return false
	}
	id, revision := m.ID, 0
	if id == "" {
		id, revision = m.ReplacesID, m.ExpectedRevision
		if revision < 1 {
			return false
		}
	}
	if id == "" {
		return false
	}
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE id=? AND scope=? AND project_id=? AND employee_id=? AND task_id=? AND (?=0 OR revision=?) AND (?='' OR source_task_id=?)`, id, m.Scope, m.ProjectID, m.EmployeeID, m.TaskID, revision, revision, sourceTask, sourceTask).Scan(&n)
	return err == nil && n == 1
}

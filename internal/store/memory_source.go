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

// Existing employee experience may retain an unavailable source. For legacy
// project facts, only user review of the exact current row in an existing
// project may keep its missing source task; ordinary writes grant no exemption.
func retainedMemorySourceTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry, sourceTask string, reviewing bool) bool {
	projectReview := reviewing && m.Scope == core.ScopeProject && m.ID != "" && m.Revision > 0 && sourceTask != "" && sourceTask == m.SourceTaskID
	if m.Scope != core.ScopeEmployee && !projectReview {
		return false
	}
	id, revision := m.ID, 0
	if projectReview {
		revision = m.Revision
	}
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

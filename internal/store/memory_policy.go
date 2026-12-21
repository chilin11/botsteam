package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	MemoryOff     = "off"
	MemoryRefOnly = "ref_only"
	MemorySummary = "summary"
)
const memoryPolicySchema = `CREATE TABLE IF NOT EXISTS project_memory_policy (
 project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 cross_project TEXT NOT NULL CHECK(cross_project IN ('off','ref_only','summary')),
 revision INTEGER NOT NULL CHECK(revision>0), updated_at DATETIME NOT NULL
);`

type MemoryPolicy struct {
	ProjectID    string `json:"project_id"`
	CrossProject string `json:"cross_project"`
	Revision     int64  `json:"revision"`
	Defaulted    bool   `json:"defaulted"`
}

var ErrInvalidMemoryPolicy = errors.New("invalid memory policy")

func validMemoryPolicy(mode string) bool {
	return mode == MemoryOff || mode == MemoryRefOnly || mode == MemorySummary
}

// A missing row on an existing project is the only default. Never infer
// permission to read foreign experiences from a missing project or a bad row.
const policyValueSQL = `SELECT CASE WHEN m.project_id IS NULL THEN 'ref_only' WHEN typeof(m.revision)='integer' AND m.revision>0 THEN m.cross_project ELSE 'off' END
 FROM projects p LEFT JOIN project_memory_policy m ON m.project_id=p.id WHERE p.id=?`
const experienceSQL = `scope='employee' AND employee_id=? AND (project_id='' OR project_id=? OR (` + policyValueSQL + `) IN ('ref_only','summary'))`
const taskMemoryScopeSQL = `scope='global' OR (` + experienceSQL + `) OR (project_id=? AND (scope='project' OR (scope='task' AND task_id=?)))`

func scopeArgs(project, employee, task string) []any {
	return []any{employee, project, project, project, task}
}

func (s *Store) ProjectMemoryPolicy(ctx context.Context, id string) (MemoryPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return memoryPolicyFor(ctx, s.db, id)
}

func memoryPolicyFor(ctx context.Context, q rowQuerier, id string) (MemoryPolicy, error) {
	p := MemoryPolicy{ProjectID: id, CrossProject: MemoryOff}
	err := q.QueryRowContext(ctx, `SELECT COALESCE(m.cross_project,'ref_only'),CASE WHEN typeof(m.revision)='integer' THEN m.revision ELSE 0 END,m.project_id IS NULL FROM projects p LEFT JOIN project_memory_policy m ON m.project_id=p.id WHERE p.id=?`, id).Scan(&p.CrossProject, &p.Revision, &p.Defaulted)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrMemoryNotFound
	}
	if err == nil && (!validMemoryPolicy(p.CrossProject) || !p.Defaulted && p.Revision <= 0) {
		err = ErrInvalidMemoryPolicy
	}
	if err != nil {
		return MemoryPolicy{ProjectID: id, CrossProject: MemoryOff}, err
	}
	return p, nil
}

// Bind the supplied identity and the receiving policy to the same snapshot as
// the runtime SELECT. A missing or invalid policy cannot authorize a read.
func taskMemoryPolicy(ctx context.Context, tx *sql.Tx, project, employee, task string) (MemoryPolicy, error) {
	t, err := memoryAudience(ctx, tx, project, task)
	if err != nil {
		return MemoryPolicy{}, err
	}
	if project == "" || task == "" || employee != t.AssignedEmployeeID {
		return MemoryPolicy{}, ErrMemoryNotFound
	}
	return memoryPolicyFor(ctx, tx, project)
}

func (s *Store) SetProjectMemoryPolicy(ctx context.Context, id, mode string, expected int64) (MemoryPolicy, error) {
	var zero MemoryPolicy
	if !validMemoryPolicy(mode) || expected < 0 {
		return zero, ErrInvalidMemoryPolicy
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(m.revision,0) FROM projects p LEFT JOIN project_memory_policy m ON m.project_id=p.id WHERE p.id=?`, id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return zero, ErrMemoryNotFound
	}
	if err != nil {
		return zero, err
	}
	if current != expected {
		return zero, ErrMemoryConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_memory_policy(project_id,cross_project,revision,updated_at) VALUES(?,?,?,?) ON CONFLICT(project_id) DO UPDATE SET cross_project=excluded.cross_project,revision=excluded.revision,updated_at=excluded.updated_at`, id, mode, expected+1, time.Now().UTC())
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return MemoryPolicy{id, mode, expected + 1, false}, nil
}

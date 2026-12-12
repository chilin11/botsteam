package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"botsteam/internal/core"
)

const memoryFeedbackSchema = `CREATE TABLE IF NOT EXISTS memory_feedback (
 memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL CHECK(revision>0),
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 type TEXT NOT NULL CHECK(type IN ('helpful','not_applicable','incorrect','outdated')),
 request_id TEXT NOT NULL UNIQUE, created_at DATETIME NOT NULL,
 PRIMARY KEY(memory_id,revision,task_id,type)
);
CREATE INDEX IF NOT EXISTS ix_feedback_task ON memory_feedback(task_id);
CREATE INDEX IF NOT EXISTS ix_feedback_project ON memory_feedback(project_id);`

type MemoryFeedback struct {
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	Revision  int    `json:"revision"`
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}
type MemoryFeedbackResult struct {
	OK bool `json:"ok"`
	MemoryRef
	Type         string `json:"type"`
	Applied      bool   `json:"applied"`
	HelpfulCount int    `json:"helpful_count"`
	NextAction   string `json:"next_action"`
}

func (s *Store) FeedbackMemory(ctx context.Context, id string, f MemoryFeedback) (MemoryFeedbackResult, error) {
	var out MemoryFeedbackResult
	if !validMemoryRef(MemoryRef{id, f.Revision}) || f.ProjectID == "" || f.TaskID == "" || len(f.RequestID) == 0 || len(f.RequestID) > 128 || strings.IndexFunc(f.RequestID, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:-", r))
	}) >= 0 {
		return out, ErrMemoryInput
	}
	switch f.Type {
	case "helpful", "not_applicable":
		out.NextAction = "none"
	case "incorrect":
		out.NextAction = "correct"
	case "outdated":
		out.NextAction = "review_archive"
	default:
		return out, ErrMemoryInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	task, err := memoryAudience(ctx, tx, f.ProjectID, f.TaskID)
	if err != nil {
		return out, err
	}
	var m core.MemoryEntry
	// Hide both the requested and current restricted revision before CAS:
	// guessing a different revision must not reveal the current editor.
	args := append([]any{id}, scopeArgs(task.ProjectID, task.AssignedEmployeeID, task.ID)...)
	args = append(args, task.ProjectID, task.ProjectID, task.ID, f.Revision)
	err = tx.QueryRowContext(ctx, `SELECT id,revision,verification,helpful_count FROM memories v
 WHERE id=? AND (`+taskMemoryScopeSQL+`) AND NOT (`+restrictedMemorySQL("?,v.revision")+`)`, args...).Scan(&m.ID, &m.Revision, &m.Verification, &m.HelpfulCount)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrMemoryNotFound
	}
	if err != nil {
		return out, err
	}
	if m.Revision != f.Revision {
		return out, conflictTx(ctx, tx, &m, "revision_mismatch")
	}
	if m.Verification != core.VerificationValidated && m.Verification != core.VerificationRecorded {
		return out, conflictTx(ctx, tx, &m, "inactive")
	}
	var collision bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_feedback WHERE request_id=? AND NOT(memory_id=? AND revision=? AND project_id=? AND task_id=? AND type=?))`, f.RequestID, id, f.Revision, f.ProjectID, f.TaskID, f.Type).Scan(&collision)
	if err != nil {
		return out, err
	}
	if collision {
		return out, ErrMemoryInput
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO memory_feedback(memory_id,revision,project_id,task_id,type,request_id,created_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(memory_id,revision,task_id,type) DO NOTHING`, id, f.Revision, f.ProjectID, f.TaskID, f.Type, f.RequestID, time.Now().UTC())
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, err
	}
	out.Applied = n == 1
	if out.Applied && f.Type == "helpful" {
		err = tx.QueryRowContext(ctx, `UPDATE memories SET helpful_count=helpful_count+1 WHERE id=? AND revision=? RETURNING helpful_count`, id, f.Revision).Scan(&m.HelpfulCount)
		if err != nil {
			return out, err
		}
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out.OK, out.MemoryRef, out.Type, out.HelpfulCount = true, MemoryRef{id, f.Revision}, f.Type, m.HelpfulCount
	return out, nil
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"botsteam/internal/core"
)

type MemoryRef struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}
type MemoryEditor struct {
	Type       string `json:"type"`
	EmployeeID string `json:"employee_id,omitempty"`
}
type MemoryWriteResult struct {
	core.MemoryEntry
	Code       string      `json:"code"`
	Changed    bool        `json:"changed"`
	ChangeType string      `json:"change_type,omitempty"`
	Previous   *MemoryRef  `json:"previous,omitempty"`
	Event      *core.Event `json:"-"`
}

func memoryResult(m core.MemoryEntry, change string, previous *MemoryRef) MemoryWriteResult {
	result := MemoryWriteResult{MemoryEntry: m, ChangeType: change, Previous: previous, Changed: change != ""}
	switch {
	case change == "create":
		result.Code = "created"
	case result.Changed:
		result.Code = "replaced"
	case inactiveMemory(&m):
		result.Code = "duplicate_archived"
	default:
		result.Code = "unchanged"
	}
	return result
}
func inactiveMemory(m *core.MemoryEntry) bool {
	return m.Verification == core.VerificationStale || m.Verification == core.VerificationRejected
}

var ErrMemoryDenied = errors.New("memory mutation not permitted")
var ErrMemoryInput = errors.New("invalid memory request")

type MemoryConflict struct {
	Tier            string        `json:"tier,omitempty"`
	Limit           int           `json:"limit,omitempty"`
	Count           int           `json:"count,omitempty"`
	Reason          string        `json:"reason"`
	CurrentRevision int           `json:"current_revision,omitempty"`
	Editor          *MemoryEditor `json:"editor,omitempty"`
}

func (c *MemoryConflict) Error() string { return ErrMemoryConflict.Error() }
func (c *MemoryConflict) Unwrap() error { return ErrMemoryConflict }
func (c *MemoryConflict) Is(target error) bool {
	return c.Reason == "core_limit" && target == ErrCoreLimit
}
func (c *MemoryConflict) MemoryConflictReason() string { return c.Reason }

// Only a recorded editor on this exact, authorized revision is trustworthy.
func conflictTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry, reason string) *MemoryConflict {
	c := &MemoryConflict{Reason: reason}
	if m == nil {
		return c
	}
	c.CurrentRevision = m.Revision
	var editor MemoryEditor
	if tx.QueryRowContext(ctx, `SELECT editor_type,employee_id FROM memory_editors WHERE memory_id=? AND revision=?`, m.ID, m.Revision).Scan(&editor.Type, &editor.EmployeeID) == nil {
		c.Editor = &editor
	}
	return c
}

type memoryWrite struct {
	options   BotMemoryOptions
	metadata  *MemoryWriteResult
	editor    *MemoryEditor
	duplicate bool
}

func (s *Store) memoryTransaction(ctx context.Context, fn func(*sql.Tx) (MemoryWriteResult, error)) (MemoryWriteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MemoryWriteResult{}, err
	}
	defer tx.Rollback()
	result, err := fn(tx)
	if err != nil {
		return MemoryWriteResult{}, err
	}
	if result.Event == nil {
		return result, tx.Commit()
	}
	if err = s.commitEvents(ctx, tx, result.Event.TaskID); err != nil {
		return MemoryWriteResult{}, err
	}
	return result, nil
}

// The audit event and the corresponding revision must commit together.
func writeMemoryEvent(ctx context.Context, tx *sql.Tx, taskID, runID, kind string, result MemoryWriteResult) (MemoryWriteResult, error) {
	if !result.Changed {
		return result, nil
	}
	if runID != "" {
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE id=? AND task_id=?)`, runID, taskID).Scan(&matches); err != nil {
			return result, err
		}
		if !matches {
			return result, ErrMemoryDenied
		}
	}
	b, err := json.Marshal(core.InputReference{Kind: "memory", ID: result.ID, Revision: result.Revision})
	if err != nil {
		return result, err
	}
	ev := &core.Event{TaskID: taskID, RunID: runID, Type: kind, Payload: string(b), CreatedAt: time.Now().UTC()}
	res, err := tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,?,?,?)`, ev.TaskID, ev.RunID, ev.Type, ev.Payload, ev.CreatedAt)
	if err != nil {
		return result, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return result, errors.New("memory event not persisted")
	}
	ev.ID, err = res.LastInsertId()
	result.Event = ev
	return result, err
}

func checkMemoryCaller(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	var valid bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND project_id=? AND assigned_employee_id=? AND read_only=0 AND kind<>?)`, t.ID, t.ProjectID, t.AssignedEmployeeID, core.TaskKindReview).Scan(&valid); err != nil {
		return err
	}
	if !valid || t.ID == "" || t.AssignedEmployeeID == "" || t.ProjectID == "" {
		return ErrMemoryDenied
	}
	return nil
}

// Employee experience follows its stable owner. A project row has no employee
// owner; only a still-verifiable originating task can authorize mutation.
func canMutateBotMemoryTx(ctx context.Context, tx *sql.Tx, t *core.Task, m *core.MemoryEntry) error {
	if err := checkMemoryCaller(ctx, tx, t); err != nil {
		return err
	}
	if m.Source != "bot" {
		return ErrMemoryDenied
	}
	switch m.Scope {
	case core.ScopeEmployee:
		if m.EmployeeID != t.AssignedEmployeeID {
			return ErrMemoryDenied
		}
		if m.ProjectID != "" && m.ProjectID != t.ProjectID {
			var mode string
			if err := tx.QueryRowContext(ctx, policyValueSQL, t.ProjectID).Scan(&mode); err != nil || mode != MemoryRefOnly && mode != MemorySummary {
				return ErrMemoryNotFound
			}
		}
	case core.ScopeProject:
		if m.ProjectID != t.ProjectID || m.SourceTaskID == "" {
			return ErrMemoryDenied
		}
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND project_id=? AND assigned_employee_id=?)`, m.SourceTaskID, t.ProjectID, t.AssignedEmployeeID).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return ErrMemoryDenied
		}
	default:
		return ErrMemoryDenied
	}
	if inactiveMemory(m) {
		return conflictTx(ctx, tx, m, "inactive")
	}
	if m.Verification != core.VerificationRecorded && m.Verification != core.VerificationCandidate {
		return ErrMemoryDenied
	}
	return nil
}

func (s *Store) SaveBotMemory(ctx context.Context, t *core.Task, m core.MemoryEntry) (MemoryWriteResult, error) {
	return s.SaveBotMemoryForRun(ctx, t, "", m)
}

func (s *Store) SaveBotMemoryForRun(ctx context.Context, t *core.Task, runID string, m core.MemoryEntry, options ...BotMemoryOptions) (MemoryWriteResult, error) {
	if t == nil || m.Source != "bot" || m.ID != "" || m.SourceTaskID != t.ID || m.ProjectID != t.ProjectID || m.Scope == core.ScopeEmployee && m.EmployeeID != t.AssignedEmployeeID {
		return MemoryWriteResult{}, ErrMemoryDenied
	}
	return s.memoryTransaction(ctx, func(tx *sql.Tx) (MemoryWriteResult, error) {
		if err := checkMemoryCaller(ctx, tx, t); err != nil {
			return MemoryWriteResult{}, err
		}
		if len(options) > 1 {
			return MemoryWriteResult{}, ErrMemoryInput
		}
		var opts BotMemoryOptions
		if len(options) == 1 {
			opts = options[0]
		}
		result, err := insertMemoryTx(ctx, tx, m, &MemoryEditor{Type: "bot", EmployeeID: t.AssignedEmployeeID}, opts)
		if err != nil {
			return result, err
		}
		return writeMemoryEvent(ctx, tx, t.ID, runID, "memory_recorded", result)
	})
}
func insertMemoryTx(ctx context.Context, tx *sql.Tx, m core.MemoryEntry, editor *MemoryEditor, opts BotMemoryOptions) (MemoryWriteResult, error) {
	if m.ReplacesID == "" && m.ExpectedRevision != 0 {
		return MemoryWriteResult{}, ErrMemoryInput
	}
	if err := validateTierRequest(m.Scope, opts.PinTier, false); err != nil {
		return MemoryWriteResult{}, err
	}
	if opts.PinTier != nil {
		m.PinTier = *opts.PinTier
	}
	if opts.Summary != nil {
		m.Summary = *opts.Summary
	}
	aliases, err := normalizeWriteAliases(m.Aliases)
	if err != nil {
		return MemoryWriteResult{}, errors.Join(ErrMemoryInput, err)
	}
	m.Aliases, m.Retrieval = aliases, nil
	if err := validateMemory(&m); err != nil {
		return MemoryWriteResult{}, errors.Join(ErrMemoryInput, err)
	}
	write := memoryWrite{editor: editor, options: opts}
	if err := saveMemoryTx(ctx, tx, &m, false, &write); err != nil {
		return MemoryWriteResult{}, err
	}
	if write.metadata != nil {
		return *write.metadata, nil
	}
	if write.duplicate {
		return memoryResult(m, "", nil), nil
	}
	if m.ReplacesID != "" {
		return memoryResult(m, "content", &MemoryRef{m.ReplacesID, m.ExpectedRevision}), nil
	}
	return memoryResult(m, "create", nil), nil
}

func (s *Store) ForgetBotMemory(ctx context.Context, projectID, employeeID, taskID, id string, revision int) (*core.MemoryEntry, error) {
	result, err := s.ForgetBotMemoryWithEvent(ctx, &core.Task{ProjectID: projectID, AssignedEmployeeID: employeeID, ID: taskID}, id, revision)
	if err != nil {
		return nil, err
	}
	return &result.MemoryEntry, nil
}
func (s *Store) ForgetBotMemoryWithEvent(ctx context.Context, t *core.Task, id string, revision int) (MemoryWriteResult, error) {
	return s.ForgetBotMemoryForRun(ctx, t, "", id, revision)
}

func (s *Store) ForgetBotMemoryForRun(ctx context.Context, t *core.Task, runID string, id string, revision int) (MemoryWriteResult, error) {
	if t == nil || id == "" {
		return MemoryWriteResult{}, ErrMemoryInput
	}
	if revision < 1 {
		return MemoryWriteResult{}, &MemoryConflict{Reason: "revision_mismatch"}
	}
	return s.memoryTransaction(ctx, func(tx *sql.Tx) (MemoryWriteResult, error) {
		m, err := scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND ((project_id=? AND scope='project') OR (`+experienceSQL+`))`, id, t.ProjectID, t.AssignedEmployeeID, t.ProjectID, t.ProjectID))
		if errors.Is(err, sql.ErrNoRows) {
			return MemoryWriteResult{}, ErrMemoryNotFound
		}
		if err != nil {
			return MemoryWriteResult{}, err
		}
		if err := canMutateBotMemoryTx(ctx, tx, t, m); err != nil {
			return MemoryWriteResult{}, err
		}
		if m.Revision != revision {
			return MemoryWriteResult{}, conflictTx(ctx, tx, m, "revision_mismatch")
		}
		m.PinTier = core.MemoryPinNone
		m.Verification, m.Revision, m.UpdatedAt = core.VerificationStale, revision+1, time.Now().UTC()
		result, err := tx.ExecContext(ctx, `UPDATE memories SET verification='stale',pin_tier='',revision=?,updated_at=? WHERE id=? AND revision=? AND source='bot' AND verification IN ('recorded','candidate')`, m.Revision, m.UpdatedAt, m.ID, revision)
		if err != nil {
			return MemoryWriteResult{}, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return MemoryWriteResult{}, ErrMemoryConflict
		}
		if err = snapshotEditedMemoryTx(ctx, tx, m, &MemoryEditor{Type: "bot", EmployeeID: t.AssignedEmployeeID}); err != nil {
			return MemoryWriteResult{}, err
		}
		return writeMemoryEvent(ctx, tx, t.ID, runID, "memory_forgotten", memoryResult(*m, "archive", &MemoryRef{id, revision}))
	})
}

// Keep the original immutable snapshot format, including legacy backfills.
// Never infer an editor for revisions that predate this journal.
func snapshotEditedMemoryTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry, editor *MemoryEditor) error {
	if err := snapshotMemoryTx(ctx, tx, m); err != nil {
		return err
	}
	if editor == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_editors(memory_id,revision,editor_type,employee_id) VALUES(?,?,?,?)`, m.ID, m.Revision, editor.Type, editor.EmployeeID)
	return err
}

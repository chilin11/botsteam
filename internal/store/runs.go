package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

func (s *Store) CreateRun(ctx context.Context, run *core.Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return insertRun(ctx, s.db, run)
}

func insertRun(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, run *core.Run) error {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO runs (id, task_id, employee_id, model_id, thinking_level, effective_model, effective_thinking, status, input_prompt, error_message, exit_code, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, run.ID, run.TaskID, run.EmployeeID, run.ModelID, run.ThinkingLevel, run.EffectiveModel, run.EffectiveThinking, run.Status, run.InputPrompt, run.ErrorMessage, run.ExitCode, run.StartedAt)
	return err
}

func (s *Store) UpdateRunEffectiveState(ctx context.Context, id, model, thinking string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET effective_model = ?, effective_thinking = ? WHERE id = ?
	`, model, thinking, id)
	return err
}

func (s *Store) FinishRun(ctx context.Context, id string, status core.RunStatus, exitCode int, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ?, exit_code = ?, error_message = ?, finished_at = ? WHERE id = ? AND finished_at IS NULL
	`, status, exitCode, errMsg, now, id)
	return err
}

func (s *Store) GetLatestRunByTask(ctx context.Context, taskID string) (*core.Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var r core.Run
	var finishedAt sql.NullTime
	row := s.db.QueryRowContext(ctx, `
		SELECT id, task_id, employee_id, model_id, thinking_level, effective_model, effective_thinking, status, input_prompt, error_message, exit_code, started_at, finished_at
		FROM runs WHERE task_id = ? ORDER BY started_at DESC LIMIT 1
	`, taskID)
	err := row.Scan(&r.ID, &r.TaskID, &r.EmployeeID, &r.ModelID, &r.ThinkingLevel, &r.EffectiveModel, &r.EffectiveThinking, &r.Status, &r.InputPrompt, &r.ErrorMessage, &r.ExitCode, &r.StartedAt, &finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if finishedAt.Valid {
		r.FinishedAt = &finishedAt.Time
	}
	return &r, nil
}

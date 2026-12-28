package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

const employeeColumns = `id, name, role, avatar, task_level, provider_id, model_id, thinking_level, instructions, auto_compact, compact_threshold, created_at, updated_at, tool_capabilities, disabled, dispatch_focus, service_tier, fallback_provider_id, fallback_model_id, fallback_thinking_level, fallback_fast_mode`

var ErrInvalidDispatchFocus = fmt.Errorf("dispatch_focus must be a valid UTF-8 string of at most %d bytes", core.MaxDispatchFocusBytes)

type EmployeeVersion struct {
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

var ErrEmployeeChanged = errors.New("employee changed; reload and review the selection")
var ErrCompactionBatch = errors.New("invalid compaction batch")

// A zero target turns compaction off without erasing each role's threshold.
func (s *Store) SetEmployeeCompaction(ctx context.Context, versions []EmployeeVersion, target int) (time.Time, error) {
	if len(versions) == 0 || len(versions) > 128 || target != 0 && (target < 50 || target > 90) {
		return time.Time{}, ErrCompactionBatch
	}
	seen := map[string]bool{}
	for _, v := range versions {
		if v.ID == "" || seen[v.ID] || v.UpdatedAt.IsZero() {
			return time.Time{}, ErrCompactionBatch
		}
		seen[v.ID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	for _, v := range versions {
		var stamp time.Time
		err := tx.QueryRowContext(ctx, `SELECT updated_at FROM employees WHERE id=?`, v.ID).Scan(&stamp)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !stamp.Equal(v.UpdatedAt)) {
			return time.Time{}, ErrEmployeeChanged
		}
		if err != nil {
			return time.Time{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE employees SET auto_compact=?, compact_threshold=COALESCE(NULLIF(?,0),compact_threshold), updated_at=? WHERE id=?`, target != 0, target, now, v.ID); err != nil {
			return time.Time{}, err
		}
	}
	return now, tx.Commit()
}

func (s *Store) GetEmployee(ctx context.Context, id string) (*core.Employee, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	emp, err := scanEmployee(s.db.QueryRowContext(ctx, `SELECT `+employeeColumns+` FROM employees WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return emp, err
}

func (s *Store) ListEmployees(ctx context.Context) ([]core.Employee, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.QueryContext(ctx, `SELECT `+employeeColumns+`
		FROM employees ORDER BY role = 'leader' DESC,
			CASE id WHEN 'bot_leader' THEN 0 WHEN 'bot_architect' THEN 1 WHEN 'bot_designer' THEN 2 WHEN 'bot_frontend' THEN 3
				WHEN 'bot_backend_senior' THEN 4 WHEN 'bot_tester' THEN 5 WHEN 'bot_reviewer' THEN 6 WHEN 'bot_researcher' THEN 7 ELSE 8 END,
			created_at ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Employee
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *emp)
	}
	return list, rows.Err()
}

func scanEmployee(row scanner) (*core.Employee, error) {
	var emp core.Employee
	var caps, serviceTier string
	if err := row.Scan(&emp.ID, &emp.Name, &emp.Role, &emp.Avatar, &emp.TaskLevel, &emp.ProviderID, &emp.ModelID, &emp.ThinkingLevel, &emp.Instructions, &emp.AutoCompact, &emp.CompactThreshold, &emp.CreatedAt, &emp.UpdatedAt, &caps, &emp.Disabled, &emp.DispatchFocus, &serviceTier, &emp.FallbackProviderID, &emp.FallbackModelID, &emp.FallbackThinkingLevel, &emp.FallbackFastMode); err != nil {
		return nil, err
	}
	emp.FastMode = serviceTier == "fast"
	if err := json.Unmarshal([]byte(caps), &emp.ToolCapabilities); err != nil {
		return nil, fmt.Errorf("employee %s tool capabilities: %w", emp.ID, err)
	}
	if err := core.ValidateToolCapabilities(emp.ToolCapabilities); err != nil {
		return nil, fmt.Errorf("employee %s tool capabilities: %w", emp.ID, err)
	}
	return &emp, nil
}

func (s *Store) UpsertEmployee(ctx context.Context, emp *core.Employee) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := core.ValidateToolCapabilities(emp.ToolCapabilities); err != nil {
		return err
	}
	focus := strings.TrimSpace(emp.DispatchFocus)
	if !utf8.ValidString(focus) || len(focus) > core.MaxDispatchFocusBytes {
		return ErrInvalidDispatchFocus
	}
	emp.DispatchFocus = focus
	if err := normalizeEmployeeFallback(emp); err != nil {
		return err
	}
	caps, err := json.Marshal(emp.ToolCapabilities)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if emp.CreatedAt.IsZero() {
		emp.CreatedAt = now
	}
	emp.UpdatedAt = now
	if emp.Avatar == "" {
		emp.Avatar = "🤖"
	}
	if emp.CompactThreshold <= 0 {
		emp.CompactThreshold = 75
	}
	serviceTier := "auto"
	if emp.FastMode {
		serviceTier = "fast"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO employees (`+employeeColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			role = excluded.role,
			avatar = excluded.avatar,
			task_level = excluded.task_level,
			provider_id = excluded.provider_id,
			model_id = excluded.model_id,
			disabled = excluded.disabled,
			thinking_level = excluded.thinking_level,
			instructions = excluded.instructions,
			dispatch_focus = excluded.dispatch_focus,
			auto_compact = excluded.auto_compact,
			compact_threshold = excluded.compact_threshold,
			tool_capabilities = excluded.tool_capabilities,
			service_tier = excluded.service_tier,
			fallback_provider_id = excluded.fallback_provider_id,
			fallback_model_id = excluded.fallback_model_id,
			fallback_thinking_level = excluded.fallback_thinking_level,
			fallback_fast_mode = excluded.fallback_fast_mode,
			updated_at = excluded.updated_at
	`, emp.ID, emp.Name, emp.Role, emp.Avatar, emp.TaskLevel, emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Instructions, emp.AutoCompact, emp.CompactThreshold, emp.CreatedAt, emp.UpdatedAt, string(caps), emp.Disabled, emp.DispatchFocus, serviceTier, emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackThinkingLevel, emp.FallbackFastMode)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) DeleteEmployee(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT role FROM employees WHERE id = ?`, id).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if role == "leader" || id == "bot_leader" {
		return errors.New("cannot delete the Coordinator")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM employees WHERE id = ?`, id); err != nil {
		return err
	}
	// Remember the deletion so the next start does not re-seed a preset role.
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO retired_seed_employees (id) VALUES (?)`, id); err != nil {
		return err
	}
	return tx.Commit()
}

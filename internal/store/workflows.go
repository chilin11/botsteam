package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Workflows are global templates: a fixed member DAG reusable by any project.
// Running one never edits it; Loops store their own frozen snapshot.

var (
	workflowKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	workflowID  = regexp.MustCompile(`^wf_[0-9a-f]{16}$`)

	ErrWorkflowConflict = errors.New("workflow changed since it was loaded; reload before saving")
	ErrWorkflowNotFound = errors.New("workflow not found")
)

const (
	MaxWorkflowSteps   = 8
	maxWorkflowListLen = 100
)

func (s *Store) migrateWorkflows() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS workflows(id TEXT PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE, description TEXT NOT NULL DEFAULT '', steps_json TEXT NOT NULL, revision INTEGER NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`); err != nil {
		return err
	}
	// A workflow Loop's frozen snapshot lives beside task_loops (whose shape is unchanged).
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS task_loop_workflows(task_id TEXT PRIMARY KEY REFERENCES tasks(id), workflow_json TEXT NOT NULL)`); err != nil {
		return err
	}
	return tx.Commit()
}

// ValidateWorkflow checks structure only (bounds, keys, acyclic dependencies).
// Member existence is checked against the live roster when saving or running.
func ValidateWorkflow(w *core.Workflow) error {
	if w == nil {
		return errors.New("workflow required")
	}
	w.Name, w.Description = strings.TrimSpace(w.Name), strings.TrimSpace(w.Description)
	if w.Name == "" || len(w.Name) > 80 || strings.ContainsAny(w.Name, "\r\n\t") {
		return errors.New("workflow name must be one line of 1–80 bytes")
	}
	if len(w.Description) > 1024 {
		return errors.New("workflow \"when to use\" must be at most 1024 bytes")
	}
	if len(w.Steps) < 1 || len(w.Steps) > MaxWorkflowSteps {
		return fmt.Errorf("workflow needs 1–%d steps", MaxWorkflowSteps)
	}
	index := map[string]int{}
	for i := range w.Steps {
		step := &w.Steps[i]
		step.Key, step.EmployeeID, step.Title = strings.TrimSpace(step.Key), strings.TrimSpace(step.EmployeeID), strings.TrimSpace(step.Title)
		step.Instructions, step.Acceptance = strings.TrimSpace(step.Instructions), strings.TrimSpace(step.Acceptance)
		label := fmt.Sprintf("step %d", i+1)
		if !workflowKey.MatchString(step.Key) {
			return fmt.Errorf("%s: key must be a lowercase slug (1–32: a-z 0-9 _ -)", label)
		}
		if _, dup := index[step.Key]; dup {
			return fmt.Errorf("%s: duplicate key %q", label, step.Key)
		}
		index[step.Key] = i
		if step.EmployeeID == "" || len(step.EmployeeID) > 128 {
			return fmt.Errorf("%s: choose a Bot", label)
		}
		if step.Title == "" || len(step.Title) > 200 || strings.ContainsAny(step.Title, "\r\n") {
			return fmt.Errorf("%s: title must be one line of 1–200 bytes", label)
		}
		// Optional role of the step; the Leader writes the actual per-run brief.
		if len(step.Instructions) > 2000 || strings.ContainsRune(step.Instructions, 0) {
			return fmt.Errorf("%s: step role must be at most 2000 bytes", label)
		}
		if len(step.Acceptance) > 2048 {
			return fmt.Errorf("%s: acceptance must be at most 2048 bytes", label)
		}
		if len(step.DependsOn) > MaxWorkflowSteps {
			return fmt.Errorf("%s: too many dependencies", label)
		}
	}
	for i, step := range w.Steps {
		seen := map[string]bool{}
		for _, dep := range step.DependsOn {
			if _, ok := index[dep]; !ok {
				return fmt.Errorf("step %d: unknown dependency %q", i+1, dep)
			}
			if dep == step.Key || seen[dep] {
				return fmt.Errorf("step %d: invalid or duplicate dependency %q", i+1, dep)
			}
			seen[dep] = true
		}
	}
	state := map[string]int{}
	var visit func(string) error
	visit = func(key string) error {
		switch state[key] {
		case 1:
			return errors.New("workflow dependencies contain a cycle")
		case 2:
			return nil
		}
		state[key] = 1
		for _, dep := range w.Steps[index[key]].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[key] = 2
		return nil
	}
	for _, step := range w.Steps {
		if err := visit(step.Key); err != nil {
			return err
		}
	}
	return nil
}

// checkMembers rejects missing Bots and Leaders: a workflow assigns worker
// members only; the Leader orchestrates and is never a step.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func checkMembers(ctx context.Context, q rowQuerier, w *core.Workflow) error {
	for i, step := range w.Steps {
		var role string
		err := q.QueryRowContext(ctx, `SELECT role FROM employees WHERE id=?`, step.EmployeeID).Scan(&role)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("step %d: Bot %q no longer exists", i+1, step.EmployeeID)
		}
		if err != nil {
			return err
		}
		if role == "leader" {
			return fmt.Errorf("step %d: the Leader orchestrates workflows and cannot be a step", i+1)
		}
	}
	return nil
}

const workflowColumns = `id,name,description,steps_json,revision,created_at,updated_at`

func scanWorkflow(row scanner) (*core.Workflow, error) {
	var w core.Workflow
	var steps string
	if err := row.Scan(&w.ID, &w.Name, &w.Description, &steps, &w.Revision, &w.CreatedAt, &w.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(steps), &w.Steps); err != nil {
		return nil, fmt.Errorf("invalid stored workflow steps: %w", err)
	}
	return &w, nil
}

// SaveWorkflow creates (empty ID) or replaces a workflow. Updates require the
// revision the editor loaded, so two windows cannot silently overwrite each other.
func (s *Store) SaveWorkflow(ctx context.Context, w *core.Workflow, expectedRevision int) error {
	if err := ValidateWorkflow(w); err != nil {
		return err
	}
	if w.ID != "" && !workflowID.MatchString(w.ID) {
		return ErrWorkflowNotFound
	}
	steps, err := json.Marshal(w.Steps)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkMembers(ctx, tx, w); err != nil {
		return err
	}
	var other string
	err = tx.QueryRowContext(ctx, `SELECT id FROM workflows WHERE name=? COLLATE NOCASE AND id<>?`, w.Name, w.ID).Scan(&other)
	if err == nil {
		return fmt.Errorf("a workflow named %q already exists", w.Name)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := time.Now().UTC()
	if w.ID == "" {
		w.ID, w.Revision, w.CreatedAt, w.UpdatedAt = core.NewID("wf"), 1, now, now
		if _, err = tx.ExecContext(ctx, `INSERT INTO workflows (`+workflowColumns+`) VALUES(?,?,?,?,?,?,?)`, w.ID, w.Name, w.Description, string(steps), w.Revision, w.CreatedAt, w.UpdatedAt); err != nil {
			return err
		}
		return tx.Commit()
	}
	old, err := scanWorkflow(tx.QueryRowContext(ctx, `SELECT `+workflowColumns+` FROM workflows WHERE id=?`, w.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWorkflowNotFound
	}
	if err != nil {
		return err
	}
	if old.Revision != expectedRevision {
		return ErrWorkflowConflict
	}
	w.Revision, w.CreatedAt, w.UpdatedAt = old.Revision+1, old.CreatedAt, now
	if _, err = tx.ExecContext(ctx, `UPDATE workflows SET name=?,description=?,steps_json=?,revision=?,updated_at=? WHERE id=? AND revision=?`, w.Name, w.Description, string(steps), w.Revision, w.UpdatedAt, w.ID, expectedRevision); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetWorkflow(ctx context.Context, id string) (*core.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, err := scanWorkflow(s.db.QueryRowContext(ctx, `SELECT `+workflowColumns+` FROM workflows WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

// FindWorkflow resolves an exact ID or a case-insensitive exact name.
func (s *Store) FindWorkflow(ctx context.Context, ref string) (*core.Workflow, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, err := scanWorkflow(s.db.QueryRowContext(ctx, `SELECT `+workflowColumns+` FROM workflows WHERE id=? OR name=? COLLATE NOCASE ORDER BY id=? DESC LIMIT 1`, ref, ref, ref))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func (s *Store) ListWorkflows(ctx context.Context) ([]core.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+workflowColumns+` FROM workflows ORDER BY name COLLATE NOCASE LIMIT ?`, maxWorkflowListLen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Workflow{}
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, rows.Err()
}

// DeleteWorkflow removes the template only. Running/finished Loops keep their
// own frozen snapshot and past plans keep their persisted receipts.
func (s *Store) DeleteWorkflow(ctx context.Context, id string, expectedRevision int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM workflows WHERE id=? AND revision=?`, id, expectedRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var revision int
		if err := s.db.QueryRowContext(ctx, `SELECT revision FROM workflows WHERE id=?`, id).Scan(&revision); errors.Is(err, sql.ErrNoRows) {
			return ErrWorkflowNotFound
		}
		return ErrWorkflowConflict
	}
	return nil
}

// CheckWorkflowMembers verifies a (possibly frozen) workflow against the live roster.
func (s *Store) CheckWorkflowMembers(ctx context.Context, w *core.Workflow) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return checkMembers(ctx, s.db, w)
}

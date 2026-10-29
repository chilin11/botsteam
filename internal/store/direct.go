package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

var (
	ErrDirectNotFound    = errors.New("Bot or project not found")
	ErrDirectActive      = errors.New("stop this Bot's directoryless work before selecting a directory")
	ErrDirectConflict    = errors.New("directoryless chat ownership conflict")
	ErrDirectoryRequired = errors.New("select a project directory first")
)

type DirectAttachment struct {
	ProjectID      string `json:"project_id"`
	ConversationID string `json:"conversation_id"`
	EmployeeID     string `json:"employee_id"`
}

func directorylessProjectTx(ctx context.Context, tx *sql.Tx, employeeID string) (*core.Project, error) {
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM employees WHERE id=?`, employeeID).Scan(&name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDirectNotFound
		}
		return nil, err
	}
	p := &core.Project{ID: core.DirectorylessProjectID(employeeID)}
	err := tx.QueryRowContext(ctx, `SELECT name,root_path,mode,default_employee_id,leader_employee_id,settings_json,created_at,updated_at FROM projects WHERE id=?`, p.ID).Scan(&p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt)
	if err == nil {
		if !core.IsDirectorylessProject(p) {
			return nil, ErrDirectConflict
		}
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	p.Name, p.Mode, p.DefaultEmployeeID, p.SettingsJSON = name, core.ModeDirect, employeeID, "{}"
	p.CreatedAt = time.Now().UTC()
	p.UpdatedAt = p.CreatedAt
	_, err = tx.ExecContext(ctx, `INSERT INTO projects(id,name,root_path,mode,default_employee_id,leader_employee_id,settings_json,created_at,updated_at) VALUES(?,?,'','direct',?,'',?,?,?)`, p.ID, p.Name, employeeID, p.SettingsJSON, p.CreatedAt, p.UpdatedAt)
	return p, err
}

// ResolveDirectorylessProject is idempotent even under concurrent API requests.
func (s *Store) ResolveDirectorylessProject(ctx context.Context, employeeID string) (*core.Project, error) {
	if strings.TrimSpace(employeeID) == "" {
		return nil, errors.New("employee_id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := directorylessProjectTx(ctx, tx, employeeID)
	if err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

// AttachDirectorylessChat only changes ownership; task/run/event/handoff IDs,
// execution settings, revisions and reference-document content are retained.
// The engine holds its dispatch mutex while calling this, covering jobs whose
// terminal task write has happened but whose process/temp cleanup is not done.
func (s *Store) AttachDirectorylessChat(ctx context.Context, employeeID, projectID string) (*DirectAttachment, error) {
	if employeeID == "" || projectID == "" {
		return nil, errors.New("employee_id and project_id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var root string
	if err = tx.QueryRowContext(ctx, `SELECT root_path FROM projects WHERE id=?`, projectID).Scan(&root); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDirectNotFound
		}
		return nil, err
	}
	if strings.TrimSpace(root) == "" || strings.HasPrefix(projectID, "direct_") {
		return nil, ErrDirectoryRequired
	}
	p, err := directorylessProjectTx(ctx, tx, employeeID)
	if err != nil {
		return nil, err
	}
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE project_id=? AND status IN ('pending','running')`, p.ID).Scan(&n); err != nil {
		return nil, err
	}
	if n != 0 {
		return nil, ErrDirectActive
	}
	// Fail closed on corrupt source rows rather than move another Bot's history.
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE project_id=? AND (assigned_employee_id<>? OR channel<>'direct' OR mode<>'direct' OR parent_id<>'')`, p.ID, employeeID).Scan(&n); err != nil {
		return nil, err
	}
	if n != 0 {
		return nil, ErrDirectConflict
	}
	// Never overwrite a project-bound skill with the same name.
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM skills a JOIN skills b ON a.employee_id=b.employee_id AND a.name=b.name WHERE a.project_id=? AND a.employee_id=? AND b.project_id=?`, p.ID, employeeID, projectID).Scan(&n); err != nil {
		return nil, err
	}
	if n != 0 {
		return nil, fmt.Errorf("%w: a target skill has the same name", ErrDirectConflict)
	}
	var title string
	err = tx.QueryRowContext(ctx, `SELECT title FROM tasks WHERE project_id=? ORDER BY created_at,id LIMIT 1`, p.ID).Scan(&title)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	now := time.Now().UTC()
	conversationID, err := newConversationTx(ctx, tx, projectID, ConversationTitle(title), core.TitleSourceDefault, now)
	if err != nil {
		return nil, err
	}
	// Revision APIs enforce ownership from their snapshots too. Move only their
	// owner fields, not the documented content, revision or verification state.
	if _, err = tx.ExecContext(ctx, `UPDATE memory_revisions SET snapshot_json=json_set(snapshot_json,'$.project_id',?,'$.conversation_id',?) WHERE memory_id IN (SELECT id FROM memories WHERE project_id=? AND (employee_id='' OR employee_id=?))`, projectID, conversationID, p.ID, employeeID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE skill_revisions SET snapshot_json=json_set(snapshot_json,'$.project_id',?) WHERE skill_id IN (SELECT id FROM skills WHERE project_id=? AND employee_id=?)`, projectID, p.ID, employeeID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE memories SET project_id=?,conversation_id=? WHERE project_id=? AND (employee_id='' OR employee_id=?)`, projectID, conversationID, p.ID, employeeID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE skills SET project_id=? WHERE project_id=? AND employee_id=?`, projectID, p.ID, employeeID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET project_id=?,channel='project',conversation_id=? WHERE project_id=? AND assigned_employee_id=? AND channel='direct'`, projectID, conversationID, p.ID, employeeID); err != nil {
		return nil, err
	}
	// Persist the reset in the SAME transaction, including for an empty chat. All
	// model-specific session names incorporate it; old Pi sessions cannot return.
	settings := map[string]json.RawMessage{}
	if err = json.Unmarshal([]byte(p.SettingsJSON), &settings); err != nil {
		return nil, err
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	settings["direct_session_generation"], _ = json.Marshal(core.NewID("gen"))
	raw, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE projects SET settings_json=?,updated_at=? WHERE id=?`, string(raw), now, p.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &DirectAttachment{ProjectID: projectID, ConversationID: conversationID, EmployeeID: employeeID}, nil
}

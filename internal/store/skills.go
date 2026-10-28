package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	skillName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	skillID   = regexp.MustCompile(`^skill_[0-9a-f]{16}$`)
)

func ValidateSkill(k *core.Skill) error {
	if k == nil || k.ProjectID == "" || k.EmployeeID == "" || !skillName.MatchString(k.Name) {
		return errors.New("skill requires project/employee owner and a lowercase slug (1-64)")
	}
	if IsBuiltinSkillName(k.Name) {
		return errors.New("skill name is reserved for a built-in skill; choose another name")
	}
	if strings.TrimSpace(k.Description) == "" || len(k.Description) > 512 || strings.ContainsAny(k.Description, "\r\n") || strings.TrimSpace(k.Body) == "" || len(k.Body) > 16*1024 || strings.ContainsRune(k.Body, 0) {
		return errors.New("skill description <=512 bytes (one line), documentation body <=16KB required")
	}
	return nil
}

const skillColumns = `id,project_id,employee_id,name,description,body,revision,active,created_at,updated_at`

func scanSkill(row scanner) (*core.Skill, error) {
	var k core.Skill
	err := row.Scan(&k.ID, &k.ProjectID, &k.EmployeeID, &k.Name, &k.Description, &k.Body, &k.Revision, &k.Active, &k.CreatedAt, &k.UpdatedAt)
	return &k, err
}
func (s *Store) SaveSkill(ctx context.Context, k *core.Skill) error {
	if err := ValidateSkill(k); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := scanSkill(tx.QueryRowContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE project_id=? AND employee_id=? AND name=?`, k.ProjectID, k.EmployeeID, k.Name))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	k.Revision = 1
	k.CreatedAt = time.Now().UTC()
	k.ID = core.NewID("skill")
	if err == nil {
		k.ID = old.ID
		k.Revision = old.Revision + 1
		k.CreatedAt = old.CreatedAt
	}
	k.UpdatedAt = time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO skills (`+skillColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(project_id,employee_id,name) DO UPDATE SET description=excluded.description,body=excluded.body,revision=excluded.revision,active=excluded.active,updated_at=excluded.updated_at`, k.ID, k.ProjectID, k.EmployeeID, k.Name, k.Description, k.Body, k.Revision, k.Active, k.CreatedAt, k.UpdatedAt)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(k)
	if _, err = tx.ExecContext(ctx, `INSERT INTO skill_revisions VALUES(?,?,?)`, k.ID, k.Revision, string(data)); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) ListSkills(ctx context.Context, projectID, employeeID string) ([]core.Skill, error) {
	if projectID == "" || employeeID == "" {
		return nil, errors.New("project and employee owners required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE project_id=? AND employee_id=? ORDER BY name`, projectID, employeeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Skill{}
	for rows.Next() {
		k, e := scanSkill(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, *k)
	}
	return append(out, BuiltinSkills()...), rows.Err()
}
func (s *Store) GetSkill(ctx context.Context, projectID, employeeID, key string) (*core.Skill, error) {
	if projectID == "" || employeeID == "" || (!skillName.MatchString(key) && !skillID.MatchString(key) && !isBuiltinSkillID(key)) {
		return nil, errors.New("invalid skill owner/name/id")
	}
	if k := builtinSkill(key); k != nil {
		return k, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, err := scanSkill(s.db.QueryRowContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE project_id=? AND employee_id=? AND active=1 AND (name=? OR id=?)`, projectID, employeeID, key, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return k, err
}
func (s *Store) GetSkillRevision(ctx context.Context, id string, revision int) (*core.Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var data string
	if err := s.db.QueryRowContext(ctx, `SELECT snapshot_json FROM skill_revisions WHERE skill_id=? AND revision=?`, id, revision).Scan(&data); err != nil {
		return nil, err
	}
	var k core.Skill
	err := json.Unmarshal([]byte(data), &k)
	return &k, err
}

// ListProjectSkills exposes metadata to the authenticated UI, never full bodies.
func (s *Store) ListProjectSkills(ctx context.Context, projectID string) ([]core.Skill, error) {
	if projectID == "" {
		return nil, errors.New("project owner required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,employee_id,name,description,'',revision,active,created_at,updated_at FROM skills WHERE project_id=? ORDER BY employee_id,name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Skill{}
	for rows.Next() {
		k, err := scanSkill(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	// Built-in documents are static app content, so the UI may preview them.
	return append(out, BuiltinSkills()...), rows.Err()
}

// SkillMetadata deliberately has no body: discovery cannot eagerly load skill text.
type SkillMetadata struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Revision    int    `json:"revision"`
	Builtin     bool   `json:"builtin,omitempty"`
}

// SearchSkills is on-demand discovery, not the authenticated UI's full listing.
// Both the record count and exact serialized JSON array bytes are bounded.
func (s *Store) SearchSkills(ctx context.Context, projectID, employeeID, query string) ([]SkillMetadata, error) {
	if len(query) > 1024 {
		return nil, errors.New("specific skill query of 1-1024 bytes required")
	}
	query = strings.TrimSpace(query)
	if projectID == "" || employeeID == "" {
		return nil, errors.New("project and employee owners required")
	}
	if query == "" || len(query) > 1024 {
		return nil, errors.New("specific skill query of 1-1024 bytes required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,description,revision FROM skills WHERE project_id=? AND employee_id=? AND active=1 ORDER BY name`, projectID, employeeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type ranked struct {
		meta  SkillMetadata
		score int
	}
	all := []ranked{}
	for rows.Next() {
		var meta SkillMetadata
		if err = rows.Scan(&meta.ID, &meta.Name, &meta.Description, &meta.Revision); err != nil {
			return nil, err
		}
		if score := RelevanceScore(meta.Name, meta.Description, query); score > 0 {
			all = append(all, ranked{meta, score})
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range BuiltinSkills() {
		if score := RelevanceScore(k.Name, k.Description, query); score > 0 {
			all = append(all, ranked{SkillMetadata{ID: k.ID, Name: k.Name, Description: k.Description, Revision: k.Revision, Builtin: true}, score})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	out, used := []SkillMetadata{}, 2 // JSON array brackets
	for _, item := range all {
		data, err := json.Marshal(item.meta)
		if err != nil {
			return nil, err
		}
		size := len(data)
		if len(out) > 0 {
			size++ // comma
		}
		if used+size > 6144 {
			continue
		}
		out, used = append(out, item.meta), used+size
		if len(out) == 5 {
			break
		}
	}
	return out, nil
}

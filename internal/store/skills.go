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
	"unicode/utf8"
)

// Skill scope: ProjectID "" applies to every project and EmployeeID "" to
// every Bot (NULL in SQLite). A Bot sees skills of its own project or global,
// for itself or for all Bots; with the same name the most specific wins:
// own > this project's team > this Bot everywhere > everyone everywhere.

var (
	// Agent Skills names: lowercase alphanumerics with single inner hyphens.
	skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	skillID   = regexp.MustCompile(`^skill_[0-9a-f]{16}$`)
)

const (
	MaxSkillDescription = 1024      // characters, per the Agent Skills spec
	MaxSkillBody        = 32 * 1024 // bytes
)

var (
	ErrSkillConflict = errors.New("skill revision changed or name already exists; read the current skill before updating")
	ErrSkillNotFound = errors.New("skill not found")
)

func ValidateSkill(k *core.Skill) error {
	if k == nil || len(k.Name) > 64 || !skillName.MatchString(k.Name) {
		return errors.New("skill name must be a lowercase slug (a-z, 0-9, single hyphens; 1-64)")
	}
	if IsBuiltinSkillName(k.Name) {
		return errors.New("skill name is reserved for a built-in skill; choose another name")
	}
	if strings.TrimSpace(k.Description) == "" || utf8.RuneCountInString(k.Description) > MaxSkillDescription || strings.ContainsAny(k.Description, "\r\n") || strings.TrimSpace(k.Body) == "" || len(k.Body) > MaxSkillBody || strings.ContainsRune(k.Body, 0) || !utf8.ValidString(k.Body+k.Description) {
		return errors.New("skill description (one line, <=1024 characters) and instructions (<=32 KB) are required")
	}
	return nil
}

const skillMetadataColumns = `id,ifnull(project_id,''),ifnull(employee_id,''),name,description,'',revision,active,created_at,updated_at`
const skillColumns = `id,ifnull(project_id,''),ifnull(employee_id,''),name,description,body,revision,active,created_at,updated_at`

func scanSkill(row scanner) (*core.Skill, error) {
	var k core.Skill
	err := row.Scan(&k.ID, &k.ProjectID, &k.EmployeeID, &k.Name, &k.Description, &k.Body, &k.Revision, &k.Active, &k.CreatedAt, &k.UpdatedAt)
	return &k, err
}

// nullable stores "" (all projects / all Bots) as NULL.
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// SaveSkill creates (revision 0) or updates one scoped skill by name (CAS).
func (s *Store) SaveSkill(ctx context.Context, k *core.Skill) error {
	return s.saveSkill(ctx, k, false)
}

// SaveRuntimeSkill updates documentation, never the user's existing active state.
func (s *Store) SaveRuntimeSkill(ctx context.Context, k *core.Skill) error {
	if k == nil || k.ProjectID == "" || k.EmployeeID == "" {
		return errors.New("runtime skills belong to the calling project and Bot")
	}
	return s.saveSkill(ctx, k, true)
}

func (s *Store) saveSkill(ctx context.Context, k *core.Skill, preserveActive bool) error {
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
	old, err := scanSkill(tx.QueryRowContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE ifnull(project_id,'')=? AND ifnull(employee_id,'')=? AND name=?`, k.ProjectID, k.EmployeeID, k.Name))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if (err == nil && (k.Revision <= 0 || k.Revision != old.Revision)) || (errors.Is(err, sql.ErrNoRows) && k.Revision != 0) {
		return ErrSkillConflict
	}
	next := *k
	next.Revision, next.CreatedAt, next.ID = 1, time.Now().UTC(), core.NewID("skill")
	if err == nil {
		next.ID, next.Revision, next.CreatedAt = old.ID, old.Revision+1, old.CreatedAt
		if preserveActive {
			next.Active = old.Active
		}
	}
	if err = writeSkill(ctx, tx, &next); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*k = next
	return nil
}

// writeSkill upserts the row by id and appends its revision snapshot.
func writeSkill(ctx context.Context, tx *sql.Tx, k *core.Skill) error {
	k.Builtin, k.UpdatedAt = false, time.Now().UTC()
	_, err := tx.ExecContext(ctx, `INSERT INTO skills (id,project_id,employee_id,name,description,body,revision,active,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET project_id=excluded.project_id,employee_id=excluded.employee_id,name=excluded.name,description=excluded.description,body=excluded.body,revision=excluded.revision,active=excluded.active,updated_at=excluded.updated_at`,
		k.ID, nullable(k.ProjectID), nullable(k.EmployeeID), k.Name, k.Description, k.Body, k.Revision, k.Active, k.CreatedAt, k.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrSkillConflict
		}
		return err
	}
	data, _ := json.Marshal(k)
	_, err = tx.ExecContext(ctx, `INSERT INTO skill_revisions VALUES(?,?,?)`, k.ID, k.Revision, string(data))
	return err
}

// UpdateSkill is the authenticated UI edit: content, active state and scope may
// all change, guarded by the revision the user last read.
func (s *Store) UpdateSkill(ctx context.Context, k *core.Skill) error {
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
	old, err := scanSkill(tx.QueryRowContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE id=?`, k.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSkillNotFound
	}
	if err != nil {
		return err
	}
	if k.Revision != old.Revision {
		return ErrSkillConflict
	}
	next := *k
	next.Revision, next.CreatedAt = old.Revision+1, old.CreatedAt
	if err = writeSkill(ctx, tx, &next); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	*k = next
	return nil
}

// DeleteSkill removes a skill and its revision history (CAS).
func (s *Store) DeleteSkill(ctx context.Context, id string, revision int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM skills WHERE id=?`, id).Scan(&current); errors.Is(err, sql.ErrNoRows) {
		return ErrSkillNotFound
	} else if err != nil {
		return err
	}
	if current != revision {
		return ErrSkillConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM skill_revisions WHERE skill_id=?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM skills WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// visibleSkills returns the skills a Bot may use in a project, one per name
// (most specific scope wins), most specific first. Built-ins are not included.
func (s *Store) visibleSkills(ctx context.Context, projectID, employeeID string, activeOnly bool) ([]core.Skill, error) {
	return s.visibleSkillRows(ctx, projectID, employeeID, activeOnly, skillColumns)
}

func (s *Store) visibleSkillRows(ctx context.Context, projectID, employeeID string, activeOnly bool, columns string) ([]core.Skill, error) {
	if projectID == "" || employeeID == "" {
		return nil, errors.New("project and employee owners required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM skills
		WHERE (project_id=? OR project_id IS NULL) AND (employee_id=? OR employee_id IS NULL) AND (?=0 OR active=1)
		ORDER BY (project_id IS NOT NULL)*2 + (employee_id IS NOT NULL) DESC, name, updated_at DESC`, projectID, employeeID, activeOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, seen := []core.Skill{}, map[string]bool{}
	for rows.Next() {
		k, err := scanSkill(rows)
		if err != nil {
			return nil, err
		}
		if !seen[k.Name] {
			seen[k.Name] = true
			out = append(out, *k)
		}
	}
	return out, rows.Err()
}

// ListSkills returns every active skill this Bot can use here, plus built-ins.
func (s *Store) ListSkills(ctx context.Context, projectID, employeeID string) ([]core.Skill, error) {
	out, err := s.visibleSkills(ctx, projectID, employeeID, true)
	if err != nil {
		return nil, err
	}
	return append(out, BuiltinSkills()...), nil
}

// GetSkill resolves a runtime read: a built-in, or an active visible skill by
// name (most specific scope) or id.
func (s *Store) GetSkill(ctx context.Context, projectID, employeeID, key string) (*core.Skill, error) {
	if projectID == "" || employeeID == "" || (!skillName.MatchString(key) && !skillID.MatchString(key) && !isBuiltinSkillID(key)) {
		return nil, errors.New("invalid skill owner/name/id")
	}
	if k := builtinSkill(key); k != nil {
		return k, nil
	}
	visible, err := s.visibleSkills(ctx, projectID, employeeID, true)
	if err != nil {
		return nil, err
	}
	for i := range visible {
		if visible[i].Name == key || visible[i].ID == key {
			return &visible[i], nil
		}
	}
	return nil, nil
}

// GetSkillByID is the authenticated UI preview/editor read (inactive included).
func (s *Store) GetSkillByID(ctx context.Context, key string) (*core.Skill, error) {
	if !skillID.MatchString(key) && !isBuiltinSkillID(key) {
		return nil, errors.New("invalid skill id")
	}
	if k := builtinSkill(key); k != nil {
		return k, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, err := scanSkill(s.db.QueryRowContext(ctx, `SELECT `+skillColumns+` FROM skills WHERE id=?`, key))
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

// ListProjectSkills exposes metadata to the authenticated UI, never full bodies:
// this project's skills and global ones (all projects), then built-ins.
func (s *Store) ListProjectSkills(ctx context.Context, projectID string) ([]core.Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+skillMetadataColumns+` FROM skills
		WHERE project_id IS NULL OR (?<>'' AND project_id=?) ORDER BY project_id IS NULL, employee_id IS NOT NULL, name`, projectID, projectID)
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
	Scope       string `json:"scope,omitempty"` // own, project, bot, global
	Builtin     bool   `json:"builtin,omitempty"`
}

func skillScope(k core.Skill) string {
	switch {
	case k.ProjectID != "" && k.EmployeeID != "":
		return "own"
	case k.ProjectID != "":
		return "project"
	case k.EmployeeID != "":
		return "bot"
	}
	return "global"
}

func metadata(k core.Skill) SkillMetadata {
	return SkillMetadata{ID: k.ID, Name: k.Name, Description: k.Description, Revision: k.Revision, Scope: skillScope(k)}
}

// boundedMetadata keeps at most limit records whose serialized JSON array fits.
func boundedMetadata(items []SkillMetadata, limit, maxBytes int) ([]SkillMetadata, bool) {
	out, used := []SkillMetadata{}, 2 // JSON array brackets
	for _, item := range items {
		data, _ := json.Marshal(item)
		size := len(data)
		if len(out) > 0 {
			size++ // comma
		}
		if len(out) == limit || used+size > maxBytes {
			return out, true
		}
		out, used = append(out, item), used+size
	}
	return out, false
}

// SkillCatalog is the bounded startup catalog of a Bot's custom skills (names
// and descriptions only). Built-ins are omitted: their tools already name them.
func (s *Store) SkillCatalog(ctx context.Context, projectID, employeeID string, limit, maxBytes int) ([]SkillMetadata, bool, error) {
	visible, err := s.visibleSkillRows(ctx, projectID, employeeID, true, skillMetadataColumns)
	if err != nil {
		return nil, false, err
	}
	items := make([]SkillMetadata, 0, len(visible))
	for _, k := range visible {
		items = append(items, metadata(k))
	}
	out, truncated := boundedMetadata(items, limit, maxBytes)
	return out, truncated, nil
}

// SearchSkills is on-demand discovery, not the authenticated UI's full listing.
// Both the record count and exact serialized JSON array bytes are bounded.
func (s *Store) SearchSkills(ctx context.Context, projectID, employeeID, query string) ([]SkillMetadata, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 1024 {
		return nil, errors.New("specific skill query of 1-1024 bytes required")
	}
	visible, err := s.visibleSkillRows(ctx, projectID, employeeID, true, skillMetadataColumns)
	if err != nil {
		return nil, err
	}
	type ranked struct {
		meta  SkillMetadata
		score int
	}
	all := []ranked{}
	for _, k := range visible {
		if score := RelevanceScore(k.Name, k.Description, query); score > 0 {
			all = append(all, ranked{metadata(k), score})
		}
	}
	for _, k := range BuiltinSkills() {
		if score := RelevanceScore(k.Name, k.Description, query); score > 0 {
			all = append(all, ranked{SkillMetadata{ID: k.ID, Name: k.Name, Description: k.Description, Revision: k.Revision, Builtin: true}, score})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	items := make([]SkillMetadata, 0, len(all))
	for _, item := range all {
		items = append(items, item.meta)
	}
	out, _ := boundedMetadata(items, 5, 6144)
	return out, nil
}

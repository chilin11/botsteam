package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

const MaxMemoryChars = 2000
const memoryColumns = `id,employee_id,project_id,scope,kind,title,content,verification,revision,created_at,updated_at,task_id,source,source_task_id,evidence,replaces_id,content_key,conversation_id,access_count,last_accessed_at,aliases_json,source_environment`

// SearchText is the derived, case-normalized text used only as a SQL candidate
// prefilter. It is recomputed on open, so writes by older binaries cannot stale it.
func SearchText(title, content string, aliases ...string) string {
	return strings.ToLower(strings.Join(append([]string{title, content}, aliases...), "\n"))
}

var ErrMemoryConflict = errors.New("memory revision conflict; reload before changing it")
var ErrMemoryNotFound = errors.New("memory not found")

func scanMemory(row scanner) (*core.MemoryEntry, error) {
	var m core.MemoryEntry
	var convID sql.NullString
	var accessCount sql.NullInt64
	var lastAccess sql.NullTime
	var aliases string
	err := row.Scan(&m.ID, &m.EmployeeID, &m.ProjectID, &m.Scope, &m.Kind, &m.Title, &m.Content, &m.Verification, &m.Revision, &m.CreatedAt, &m.UpdatedAt, &m.TaskID, &m.Source, &m.SourceTaskID, &m.Evidence, &m.ReplacesID, &m.ContentKey, &convID, &accessCount, &lastAccess, &aliases, &m.SourceEnvironment)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(aliases), &m.Aliases); err != nil {
		return nil, fmt.Errorf("invalid memory aliases: %w", err)
	}
	m.ConversationID = convID.String
	m.AccessCount = int(accessCount.Int64)
	if lastAccess.Valid {
		t := lastAccess.Time.UTC()
		m.LastAccessedAt = &t
	}
	return &m, nil
}

// Code identifiers and paths are case-sensitive. Never merge different facts by lowercasing them.
func ContentKey(content string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(content), " ")))
	return hex.EncodeToString(sum[:])
}

// Defense in depth, not a claim to detect every possible secret. Nothing matching
// these high-confidence credential forms may enter memory, including evidence.
var memorySecret = regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk-[a-z0-9_-]{16,}|gh[pousr]_[a-z0-9]{20,}|github_pat_[a-z0-9_]{20,})\b|\bbearer\s+[a-z0-9_.=-]{16,}|(?:api[_-]?key|access[_-]?token|password|passwd|密码|密钥)\s*[=:：]\s*["']?[^\s"'<>]{12,}`)

func validateMemory(m *core.MemoryEntry) error {
	if m == nil {
		return errors.New("memory required")
	}
	for _, text := range []string{m.Title, m.Content, m.Evidence, m.Kind, m.Source, m.SourceEnvironment} {
		if !utf8.ValidString(text) || strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 {
			return errors.New("memory must contain valid UTF-8 text without control characters")
		}
	}
	m.Title, m.Content, m.Evidence = strings.TrimSpace(m.Title), strings.TrimSpace(m.Content), strings.TrimSpace(m.Evidence)
	if m.Title == "" || m.Content == "" || len(m.Title) > 512 || utf8.RuneCountInString(m.Content) > MaxMemoryChars || len(m.Evidence) > 2048 || len(m.Source) > 128 || len(m.Kind) > 64 || len(m.SourceEnvironment) > 160 || strings.IndexFunc(m.SourceEnvironment, unicode.IsControl) >= 0 {
		return errors.New("memory requires title <=512 bytes, content <=2000 characters, evidence <=2048 bytes")
	}
	if memorySecret.MatchString(m.Title + "\n" + m.Content + "\n" + m.Evidence) {
		return errors.New("possible credential detected; remove secrets before saving memory")
	}
	if m.Kind == "" {
		m.Kind = "lesson"
	}
	switch m.Scope {
	case core.ScopeGlobal:
		if m.EmployeeID != "" || m.ProjectID != "" || m.TaskID != "" {
			return errors.New("global memory cannot have private owners")
		}
	case core.ScopeProject:
		if m.ProjectID == "" || m.EmployeeID != "" || m.TaskID != "" {
			return errors.New("project memory requires only project owner")
		}
	case core.ScopeEmployee:
		if m.EmployeeID == "" || m.TaskID != "" {
			return errors.New("employee memory requires employee owner and no task owner")
		}
	case core.ScopeTask:
		if m.TaskID == "" || m.ProjectID == "" || m.EmployeeID != "" {
			return errors.New("task memory requires task AND project owner")
		}
	default:
		return errors.New("invalid memory scope")
	}
	if m.Verification == "" {
		m.Verification = core.VerificationCandidate
		if m.Source == "bot" {
			m.Verification = core.VerificationRecorded
		}
	}
	switch m.Verification {
	case core.VerificationRecorded, core.VerificationCandidate, core.VerificationRejected, core.VerificationStale:
	case core.VerificationValidated:
		if m.Evidence == "" {
			m.Evidence = "manually verified"
		}
		if m.Source == "" {
			m.Source = "user"
		}
	default:
		return errors.New("invalid verification status")
	}
	if m.Source == "bot" && (m.SourceTaskID == "" || m.ProjectID == "" || (m.Scope != core.ScopeEmployee && m.Scope != core.ScopeProject) || m.Verification != core.VerificationRecorded) {
		return errors.New("bot may only record project-local, unverified memory with task provenance")
	}
	return nil
}

func sameMemoryOwner(a, b *core.MemoryEntry) bool {
	return a.Scope == b.Scope && a.ProjectID == b.ProjectID && a.EmployeeID == b.EmployeeID && a.TaskID == b.TaskID
}

// SaveMemory updates only an explicitly pinned revision; duplicate facts are
// idempotent and never reset trust status or overwrite original provenance.
// The caller's value changes only after a successful commit.
func (s *Store) SaveMemory(ctx context.Context, m *core.MemoryEntry) error {
	if m == nil {
		return errors.New("memory required")
	}
	next := *m
	aliases, err := normalizeMemoryAliases(next.Aliases)
	if err != nil {
		return err
	}
	next.Aliases, next.Retrieval = aliases, nil
	if err := validateMemory(&next); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = saveMemoryTx(ctx, tx, &next); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	*m = next
	return nil
}

func saveMemoryTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry) error {
	exists := func(table, id string) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE id=?`, id).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%s owner not found", table)
		}
		return nil
	}
	if m.ProjectID != "" {
		if err := exists("projects", m.ProjectID); err != nil && !retainedMemorySourceTx(ctx, tx, m, "") {
			return err
		}
	}
	if m.EmployeeID != "" {
		if err := exists("employees", m.EmployeeID); err != nil {
			return err
		}
	}
	for _, taskID := range []string{m.TaskID, m.SourceTaskID} {
		if taskID == "" {
			continue
		}
		var project, employee, convID string
		if err := tx.QueryRowContext(ctx, `SELECT project_id,assigned_employee_id,conversation_id FROM tasks WHERE id=?`, taskID).Scan(&project, &employee, &convID); err != nil {
			if errors.Is(err, sql.ErrNoRows) && retainedMemorySourceTx(ctx, tx, m, taskID) {
				continue
			}
			return err
		}
		if err := checkMemorySourceProjectTx(ctx, tx, m, taskID, project); err != nil {
			return err
		}
		if m.Source == "bot" && m.Scope == core.ScopeEmployee && employee != m.EmployeeID {
			return errors.New("memory source belongs to another employee")
		}
		if m.ConversationID == "" && convID != "" && project == m.ProjectID {
			m.ConversationID = convID
		}
	}
	m.ContentKey = ContentKey(m.Content)
	var old *core.MemoryEntry
	if m.ID != "" {
		var err error
		old, err = scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=?`, m.ID))
		if errors.Is(err, sql.ErrNoRows) {
			old = nil
		} else if err != nil {
			return err
		}
		if old != nil {
			if !sameMemoryOwner(old, m) {
				return errors.New("memory ownership is immutable")
			}
			if m.Revision != old.Revision {
				return ErrMemoryConflict
			}
			if m.Source == "bot" {
				return errors.New("bot cannot overwrite existing memory; save a replacement")
			}
		}
	}
	var replaced *core.MemoryEntry
	if m.ReplacesID != "" {
		var err error
		replaced, err = scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=?`, m.ReplacesID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMemoryNotFound
		}
		if err != nil {
			return err
		}
		ownExperience := m.Scope == core.ScopeEmployee && replaced.Scope == core.ScopeEmployee && m.EmployeeID != "" && m.EmployeeID == replaced.EmployeeID && m.TaskID == replaced.TaskID
		if !(sameMemoryOwner(replaced, m) || ownExperience) || replaced.ID == m.ID {
			return errors.New("replacement must have same ownership and different id")
		}
		if old == nil && (m.ExpectedRevision < 1 || m.ExpectedRevision != replaced.Revision) {
			return ErrMemoryConflict
		}
		if m.Source == "bot" && !botMutableMemory(replaced) {
			return errors.New("bot cannot replace user-managed, confirmed or revoked memory")
		}
	}
	// Compute keys from stored text as well: legacy databases used case-folded keys.
	rows, err := tx.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE scope=? AND project_id=? AND employee_id=? AND task_id=? ORDER BY created_at,id`, m.Scope, m.ProjectID, m.EmployeeID, m.TaskID)
	if err != nil {
		return err
	}
	var duplicate *core.MemoryEntry
	for rows.Next() {
		entry, err := scanMemory(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if ContentKey(entry.Content) == m.ContentKey && entry.ID != m.ID {
			duplicate = entry
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if duplicate != nil {
		if old != nil {
			return errors.New("content duplicates another memory")
		}
		if replaced != nil && duplicate.ID != replaced.ID {
			return errors.New("replacement content already exists; original memory was not changed")
		}
		*m = *duplicate
		return nil
	}
	now := time.Now().UTC()
	m.Revision, m.CreatedAt = 1, now
	if old != nil {
		m.Revision, m.CreatedAt = old.Revision+1, old.CreatedAt
	}
	m.UpdatedAt = now
	if m.ID == "" {
		m.ID = core.NewID("mem")
	}
	if replaced != nil {
		botReplacement := m.Source == "bot" && m.Verification == core.VerificationRecorded
		// A Bot-recorded replacement already archived its target at creation.
		// Optional later user confirmation must not try to archive it again.
		alreadyReplaced := old != nil && old.Source == "bot" && old.Verification == core.VerificationRecorded && old.ReplacesID == replaced.ID
		if botReplacement || (!alreadyReplaced && m.Verification == core.VerificationValidated && (old == nil || old.Verification != core.VerificationValidated)) {
			if old != nil {
				if err := checkReplacementRevisionTx(ctx, tx, old, replaced); err != nil {
					return err
				}
			}
			if replaced.Verification == core.VerificationStale || replaced.Verification == core.VerificationRejected {
				return ErrMemoryConflict
			}
			replaced.Verification, replaced.Revision, replaced.UpdatedAt = core.VerificationStale, replaced.Revision+1, now
			result, err := tx.ExecContext(ctx, `UPDATE memories SET verification='stale',revision=?,updated_at=? WHERE id=? AND revision=?`, replaced.Revision, now, replaced.ID, replaced.Revision-1)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return ErrMemoryConflict
			}
			if err = snapshotMemoryTx(ctx, tx, replaced); err != nil {
				return err
			}
		}
	}
	aliasesJSON, err := json.Marshal(m.Aliases)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memories (`+memoryColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,title=excluded.title,content=excluded.content,verification=excluded.verification,revision=excluded.revision,updated_at=excluded.updated_at,source=excluded.source,source_task_id=excluded.source_task_id,evidence=excluded.evidence,replaces_id=excluded.replaces_id,content_key=excluded.content_key,conversation_id=excluded.conversation_id,access_count=excluded.access_count,last_accessed_at=excluded.last_accessed_at,aliases_json=excluded.aliases_json,source_environment=excluded.source_environment`, m.ID, m.EmployeeID, m.ProjectID, m.Scope, m.Kind, m.Title, m.Content, m.Verification, m.Revision, m.CreatedAt, m.UpdatedAt, m.TaskID, m.Source, m.SourceTaskID, m.Evidence, m.ReplacesID, m.ContentKey, m.ConversationID, m.AccessCount, m.LastAccessedAt, string(aliasesJSON), m.SourceEnvironment)
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE memories SET search_text=? WHERE id=?`, SearchText(m.Title, m.Content, m.Aliases...), m.ID)
	}
	if err != nil {
		return err
	}
	return snapshotMemoryTx(ctx, tx, m)
}

func (s *Store) GetMemory(ctx context.Context, id string) (*core.MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, err := scanMemory(s.db.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	return m, err
}

// Bot operations cannot change user-managed/confirmed facts, even when visible.
func botMutableMemory(m *core.MemoryEntry) bool {
	return m.Source == "bot" && (m.Verification == core.VerificationRecorded || m.Verification == core.VerificationCandidate)
}

// ForgetBotMemory archives one exact revision. Scope and caller identity are
// checked in the same transaction as the CAS update and immutable snapshot.
func (s *Store) ForgetBotMemory(ctx context.Context, projectID, employeeID, taskID, id string, revision int) (*core.MemoryEntry, error) {
	if projectID == "" || employeeID == "" || taskID == "" || id == "" {
		return nil, errors.New("memory id and task owners required")
	}
	if revision < 1 {
		return nil, ErrMemoryConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var project, employee string
	if err = tx.QueryRowContext(ctx, `SELECT project_id,assigned_employee_id FROM tasks WHERE id=?`, taskID).Scan(&project, &employee); err != nil {
		return nil, err
	}
	if project != projectID || employee != employeeID {
		return nil, errors.New("memory caller owner mismatch")
	}
	// Project facts are corrected in their project; a Bot's own experience can be
	// corrected from any project it later works in.
	m, err := scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND ((project_id=? AND scope='project') OR (scope='employee' AND employee_id=?))`, id, projectID, employeeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	if err != nil {
		return nil, err
	}
	if m.Revision != revision {
		return nil, ErrMemoryConflict
	}
	if !botMutableMemory(m) {
		return nil, errors.New("bot cannot forget user-managed, confirmed or revoked memory")
	}
	m.Verification, m.Revision, m.UpdatedAt = core.VerificationStale, revision+1, time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE memories SET verification='stale',revision=?,updated_at=? WHERE id=? AND revision=? AND source='bot' AND verification IN ('recorded','candidate')`, m.Revision, m.UpdatedAt, m.ID, revision)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, ErrMemoryConflict
	}
	if err = snapshotMemoryTx(ctx, tx, m); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return m, nil
}

// ReviewMemory never trusts model-supplied verification/evidence as confirmation.
// projectID is an exact visibility boundary; empty means explicitly generic memory.
func (s *Store) ReviewMemory(ctx context.Context, id, projectID string, revision int, status core.VerificationStatus, evidence string) (*core.MemoryEntry, error) {
	if revision < 1 {
		return nil, ErrMemoryConflict
	}
	if status != core.VerificationValidated && status != core.VerificationRejected && status != core.VerificationStale {
		return nil, errors.New("review must validate, reject or archive")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND project_id=?`, id, projectID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	if err != nil {
		return nil, err
	}
	if m.Revision != revision {
		return nil, ErrMemoryConflict
	}
	if m.Verification == status {
		return m, nil
	}
	// Revoked facts cannot be silently resurrected; submit a new replacement fact.
	if m.Verification == core.VerificationStale || m.Verification == core.VerificationRejected {
		return nil, errors.New("revoked memory cannot be reactivated; propose a new fact")
	}
	if status == core.VerificationRejected && m.Verification != core.VerificationCandidate {
		return nil, errors.New("only candidates can be rejected; archive active facts")
	}
	m.Verification = status
	// Provenance is retained in the old immutable revision; the new one records the reviewer.
	m.Source = "user_review"
	if strings.TrimSpace(evidence) != "" {
		m.Evidence = evidence
	} else if status == core.VerificationValidated {
		m.Evidence = "User confirmed in knowledge panel; original evidence is available in the previous revision."
	}
	// Revocation must remain possible even for a legacy fact containing a secret.
	if status == core.VerificationValidated {
		if err = validateMemory(m); err != nil {
			return nil, err
		}
	} else if len(m.Evidence) > 2048 || memorySecret.MatchString(evidence) {
		return nil, errors.New("invalid review evidence")
	}
	if err = saveMemoryTx(ctx, tx, m); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) GetMemoryRevision(ctx context.Context, id string, revision int) (*core.MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT snapshot_json FROM memory_revisions WHERE memory_id=? AND revision=?`, id, revision).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	if err != nil {
		return nil, err
	}
	var m core.MemoryEntry
	err = json.Unmarshal([]byte(data), &m)
	return &m, err
}

type MemoryFilter struct {
	ProjectID           string
	EmployeeID          string
	Scope               core.MemoryScope
	Verification        core.VerificationStatus
	Query               string
	Limit               int
	Offset              int
	AllEmployeeProjects bool // explicit authenticated management query; never runtime recall
}

// Management listing is distinct from recall: candidates/revoked records must be
// visible for review, but never injected into model prompts.
func (s *Store) ListMemories(ctx context.Context, f MemoryFilter) ([]core.MemoryEntry, error) {
	where, args := "project_id=?", []any{f.ProjectID}
	if f.AllEmployeeProjects && (f.Scope != core.ScopeEmployee || f.EmployeeID == "" || f.ProjectID != "") {
		return nil, errors.New("all_projects requires an employee owner and no project filter")
	}
	if f.ProjectID == "" {
		switch f.Scope {
		case core.ScopeGlobal:
			where = "scope='global' AND project_id=''"
		case core.ScopeEmployee:
			if f.EmployeeID == "" {
				return nil, errors.New("employee owner required")
			}
			where = "scope='employee' AND project_id=''"
			if f.AllEmployeeProjects {
				where = "scope='employee'"
			}
		default:
			return nil, errors.New("explicit project or generic memory scope required")
		}
		args = nil
	}
	if f.Scope != "" {
		switch f.Scope {
		case core.ScopeProject, core.ScopeEmployee, core.ScopeTask, core.ScopeGlobal:
		default:
			return nil, errors.New("invalid memory scope")
		}
		where += " AND scope=?"
		args = append(args, f.Scope)
	}
	if f.EmployeeID != "" {
		where += " AND employee_id=?"
		args = append(args, f.EmployeeID)
	}
	if f.Verification != "" {
		switch f.Verification {
		case core.VerificationRecorded, core.VerificationCandidate, core.VerificationValidated, core.VerificationRejected, core.VerificationStale:
		default:
			return nil, errors.New("invalid verification status")
		}
		where += " AND verification=?"
		args = append(args, f.Verification)
	}
	if len(f.Query) > 1024 {
		return nil, errors.New("memory query exceeds 1024 bytes")
	}
	if f.Query != "" {
		where += " AND instr(search_text,?)>0"
		args = append(args, strings.ToLower(f.Query))
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 100
	}
	if f.Offset < 0 {
		return nil, errors.New("invalid memory offset")
	}
	args = append(args, f.Limit, f.Offset)
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE `+where+` ORDER BY CASE verification WHEN 'recorded' THEN 0 WHEN 'validated' THEN 1 WHEN 'candidate' THEN 2 ELSE 3 END, updated_at DESC,id LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.MemoryEntry{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		if f.Query != "" {
			m.Retrieval, _ = ExplainMemoryMatch(*m, f.Query)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// queryTokens maps each search token to whether it is a Han bigram/character.
func queryTokens(query string) map[string]bool {
	tokens := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		runes := []rune(word)
		for i := 0; i < len(runes); {
			start, han := i, unicode.Is(unicode.Han, runes[i])
			for i < len(runes) && unicode.Is(unicode.Han, runes[i]) == han {
				i++
			}
			part := string(runes[start:i])
			if han {
				for j := start; j+1 < i; j++ {
					tokens[string(runes[j:j+2])] = true
				}
				if i-start == 1 {
					tokens[part] = true
				}
			} else if len(part) >= 2 {
				tokens[part] = false
				for _, p := range strings.Split(part, "_") {
					if len(p) >= 2 {
						tokens[p] = false
					}
				}
			}
		}
	}
	return tokens
}

// RelevanceScore is the shared legacy matcher for skills and task history.
// Memory recall uses ExplainMemoryMatch for relevance gating and aliases.
func RelevanceScore(title, content, query string) int {
	title, content = strings.ToLower(title), strings.ToLower(content)
	tokens := queryTokens(query)
	match := func(text, token string, han bool) bool {
		if han {
			return strings.Contains(text, token)
		}
		for _, word := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if word == token {
				return true
			}
		}
		return strings.Contains(token, "_") && strings.Contains(text, token)
	}
	score := 0
	hitTokens := 0
	for token, han := range tokens {
		tHit := match(title, token, han)
		cHit := match(content, token, han)
		if tHit {
			score += 6
		}
		if cHit {
			score++
		}
		if tHit || cHit {
			hitTokens++
		}
	}
	trimmed := strings.ToLower(strings.TrimSpace(query))
	if len(trimmed) >= 3 && score > 0 {
		if strings.Contains(title, trimmed) {
			score += 12
		} else if strings.Contains(content, trimmed) {
			score += 4
		}
	}
	if len(tokens) > 1 && hitTokens == len(tokens) && score > 0 {
		score += 4
	}
	return score
}

// searchPrefilter is disabled only by the equivalence test to compute the oracle.
var searchPrefilter = true

func (s *Store) searchMemories(ctx context.Context, where, query string, limit int, args ...any) ([]core.MemoryEntry, error) {
	return s.searchMemoriesInContext(ctx, where, query, "", "", limit, args...)
}

func (s *Store) searchMemoriesInContext(ctx context.Context, where, query, currentConvID, currentProject string, limit int, args ...any) ([]core.MemoryEntry, error) {
	if len(query) > 4096 {
		return nil, errors.New("memory query exceeds limit")
	}
	tokens := memoryQueryTokens(query)
	if len(tokens) == 0 {
		return []core.MemoryEntry{}, nil
	}
	// A match must contain at least one effective token in title/content/aliases.
	// SQL only prefilters candidates; the same matcher gates every final result.
	prefilter := ""
	if searchPrefilter {
		terms := []string{"search_text=''"}
		for token := range tokens {
			terms = append(terms, "instr(search_text,?)>0")
			args = append(args, token)
		}
		prefilter = " AND (" + strings.Join(terms, " OR ") + ")"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE verification IN ('validated','recorded') AND (`+where+`)`+prefilter, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type ranked struct {
		m        core.MemoryEntry
		score    int
		sameConv bool
		sameProj bool
	}
	all := []ranked{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		_, aliasErr := normalizeMemoryAliases(m.Aliases)
		if aliasErr != nil || utf8.RuneCountInString(m.Content) > MaxMemoryChars || memorySecret.MatchString(m.Title+"\n"+m.Content+"\n"+m.Evidence) {
			continue
		}
		match, score := ExplainMemoryMatch(*m, query)
		if score == 0 {
			continue
		}
		m.Retrieval = match
		sameConv := currentConvID != "" && m.ConversationID != "" && m.ConversationID == currentConvID
		all = append(all, ranked{*m, score, sameConv, currentProject != "" && m.ProjectID == currentProject})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.sameProj != b.sameProj {
			return a.sameProj // experience from this project first, then other projects
		}
		if a.sameConv != b.sameConv {
			return a.sameConv
		}
		if !a.m.UpdatedAt.Equal(b.m.UpdatedAt) {
			return a.m.UpdatedAt.After(b.m.UpdatedAt)
		}
		return a.m.ID < b.m.ID
	})
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	// Distinct owners/provenance must remain distinct even when their text matches.
	out := []core.MemoryEntry{}
	for _, r := range all {
		out = append(out, r.m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *Store) SearchMemories(ctx context.Context, scope core.MemoryScope, owner, query string, limit int) ([]core.MemoryEntry, error) {
	switch scope {
	case core.ScopeGlobal:
		if owner != "" {
			return nil, errors.New("global owner must be empty")
		}
		return s.searchMemories(ctx, `scope='global'`, query, limit)
	case core.ScopeProject:
		if owner == "" {
			return nil, errors.New("project owner required")
		}
		return s.searchMemories(ctx, `scope='project' AND project_id=?`, query, limit, owner)
	case core.ScopeEmployee:
		if owner == "" {
			return nil, errors.New("employee owner required")
		}
		return s.searchMemories(ctx, `scope='employee' AND employee_id=? AND project_id=''`, query, limit, owner)
	case core.ScopeTask:
		if owner == "" {
			return nil, errors.New("task owner required")
		}
		return s.searchMemories(ctx, `scope='task' AND task_id=?`, query, limit, owner)
	default:
		return nil, errors.New("invalid memory scope")
	}
}

func (s *Store) SearchTaskMemories(ctx context.Context, projectID, employeeID, taskID, query string, limit int) ([]core.MemoryEntry, error) {
	if projectID == "" || employeeID == "" || taskID == "" {
		return nil, errors.New("project, employee and task owners required")
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("specific memory query required")
	}
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task == nil || task.ProjectID != projectID || task.AssignedEmployeeID != employeeID {
		return nil, errors.New("memory search owner mismatch")
	}
	// A Bot's own experience follows it across every project it has worked on;
	// project-shared facts and task notes stay in their project, and another
	// Bot's private experience is never visible.
	return s.searchMemoriesInContext(ctx, `scope='global' OR (scope='employee' AND employee_id=?) OR (project_id=? AND (scope='project' OR (scope='task' AND task_id=?)))`, query, task.ConversationID, projectID, limit, employeeID, projectID, taskID)
}

// RecordMemoryAccess tracks recall delivery, not adoption, success or validation.
func (s *Store) RecordMemoryAccess(ctx context.Context, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(ids)+1)
	args = append(args, at.UTC())
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE memories SET access_count=access_count+1, last_accessed_at=? WHERE id IN (`+placeholders+`)`, args...)
	return err
}

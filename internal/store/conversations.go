package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
)

// Schema changes here are additive and idempotent and never bump user_version, so an
// older binary (rollback) can still open the database. Rows it writes without the new
// columns are repaired by syncDerived on the next open.

var ErrConversationNotFound = errors.New("conversation not found")

const conversationColumns = `c.id,c.project_id,c.title,c.title_source,c.archived,c.created_at,c.updated_at,COALESCE((SELECT j.id FROM loop_jobs j WHERE j.conversation_id=c.id),''),COALESCE((SELECT m.models_json FROM conversation_model_settings m WHERE m.conversation_id=c.id),'{}'),COALESCE((SELECT m.revision FROM conversation_model_settings m WHERE m.conversation_id=c.id),0),
 (SELECT f.employee_id FROM conversation_forks f WHERE f.conversation_id=c.id)`

func scanConversation(row scanner) (*core.Conversation, error) {
	var c core.Conversation
	var archived int
	var models string
	var forkEmployee sql.NullString
	err := row.Scan(&c.ID, &c.ProjectID, &c.Title, &c.TitleSource, &archived, &c.CreatedAt, &c.UpdatedAt, &c.LoopID, &models, &c.ModelRevision, &forkEmployee, &c.TurnCount, &c.ActiveCount)
	c.Forked, c.ForkEmployeeID = forkEmployee.Valid, forkEmployee.String
	if err == nil {
		err = json.Unmarshal([]byte(models), &c.ModelOverrides)
	}
	c.Archived = archived != 0
	return &c, err
}

const conversationStats = `,(SELECT count(*) FROM tasks t WHERE t.conversation_id=c.id AND t.parent_id=''),(SELECT count(*) FROM tasks t WHERE t.conversation_id=c.id AND t.status IN ('pending','running'))`

// Sidebar activity is derived from durable work, not settings/rename timestamps,
// telemetry or list reads. Members inherit the same conversation as their root.
const taskActivity = `t.activity_at`
const projectActivity = `(SELECT max(t.activity_at) FROM tasks t WHERE t.conversation_id=c.id AND t.project_id=c.project_id AND t.channel='project')`
const hasProjectRoot = `EXISTS(SELECT 1 FROM tasks t WHERE t.project_id=c.project_id AND t.conversation_id=c.id AND t.channel='project' AND t.parent_id='')`

const conversationOrder = `max(c.created_at, coalesce((SELECT max(` + taskActivity + `) FROM tasks t WHERE t.conversation_id=c.id), '')) DESC, c.created_at DESC, c.id`

// ConversationTitle derives a one-line default title from the first message.
func ConversationTitle(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= 60 {
		return text
	}
	r := []rune(text)
	return string(r[:60]) + "…"
}

func newConversationTx(ctx context.Context, tx *sql.Tx, projectID, title, source string, at time.Time) (string, error) {
	id := core.NewID("conv")
	_, err := tx.ExecContext(ctx, `INSERT INTO conversations(id,project_id,title,title_source,archived,created_at,updated_at) VALUES(?,?,?,?,0,?,?)`, id, projectID, title, source, at, at)
	return id, err
}

// bindConversationTx attaches a root project-chat task to its conversation: the requested
// one (same project, not archived) or, for legacy callers, the most recently used one.
// The first message fills an empty default title; a manual title is never overwritten.
func bindConversationTx(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	now := time.Now().UTC()
	if t.ConversationID == "" {
		err := tx.QueryRowContext(ctx, `SELECT c.id FROM conversations c WHERE c.project_id=? AND c.archived=0 AND NOT EXISTS (SELECT 1 FROM conversation_forks f WHERE f.conversation_id=c.id) AND NOT EXISTS (SELECT 1 FROM loop_jobs j WHERE j.conversation_id=c.id) ORDER BY `+conversationOrder+` LIMIT 1`, t.ProjectID).Scan(&t.ConversationID)
		if errors.Is(err, sql.ErrNoRows) {
			t.ConversationID, err = newConversationTx(ctx, tx, t.ProjectID, "", core.TitleSourceDefault, now)
		}
		if err != nil {
			return err
		}
	} else {
		var project, loopID string
		var archived int
		err := tx.QueryRowContext(ctx, `SELECT c.project_id,c.archived,COALESCE(j.id,'') FROM conversations c LEFT JOIN loop_jobs j ON j.conversation_id=c.id WHERE c.id=?`, t.ConversationID).Scan(&project, &archived, &loopID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && project != t.ProjectID) {
			return ErrConversationNotFound
		}
		if err != nil {
			return err
		}
		if loopID != "" && (t.Loop == nil || t.Loop.JobID != loopID) {
			return errors.New("conversation belongs to a Loop; ordinary root tasks cannot write to it")
		}
		if archived != 0 {
			return errors.New("conversation is archived; restore it before sending")
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET updated_at=?, title=CASE WHEN title='' AND title_source='default' THEN ? ELSE title END WHERE id=?`, now, ConversationTitle(t.Title), t.ConversationID)
	return err
}

// syncDerived backfills conversation membership and the memory search text. Existing
// columns are never rewritten; only conversation_id/search_text and new rows change.
func (s *Store) syncDerived() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT project_id,min(created_at),max(updated_at) FROM tasks WHERE channel='project' AND parent_id='' AND conversation_id='' GROUP BY project_id`)
	if err != nil {
		return err
	}
	type orphan struct {
		project       string
		first, latest time.Time
	}
	orphans := []orphan{}
	for rows.Next() {
		var o orphan
		var first, latest string
		if err = rows.Scan(&o.project, &first, &latest); err != nil {
			rows.Close()
			return err
		}
		o.first, o.latest = parseSQLiteTime(first), parseSQLiteTime(latest)
		orphans = append(orphans, o)
	}
	rows.Close()
	for _, o := range orphans {
		var id string
		err = tx.QueryRowContext(ctx, `SELECT c.id FROM conversations c WHERE c.project_id=? AND c.archived=0 AND NOT EXISTS (SELECT 1 FROM conversation_forks f WHERE f.conversation_id=c.id) AND NOT EXISTS (SELECT 1 FROM loop_jobs j WHERE j.conversation_id=c.id) ORDER BY c.updated_at DESC,c.id DESC LIMIT 1`, o.project).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			var title string
			_ = tx.QueryRowContext(ctx, `SELECT title FROM tasks WHERE project_id=? AND channel='project' AND parent_id='' AND conversation_id='' ORDER BY created_at,id LIMIT 1`, o.project).Scan(&title)
			if id, err = newConversationTx(ctx, tx, o.project, ConversationTitle(title), core.TitleSourceDefault, o.first); err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE conversations SET updated_at=? WHERE id=?`, o.latest, id)
			}
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET conversation_id=? WHERE project_id=? AND channel='project' AND parent_id='' AND conversation_id=''`, id, o.project); err != nil {
			return err
		}
	}
	// Members inherit their parent's conversation; repeat for nested children.
	for range 4 {
		result, err := tx.ExecContext(ctx, `UPDATE tasks SET conversation_id=(SELECT p.conversation_id FROM tasks p WHERE p.id=tasks.parent_id) WHERE conversation_id='' AND parent_id<>'' AND channel='project' AND (SELECT p.conversation_id FROM tasks p WHERE p.id=tasks.parent_id)<>''`)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			break
		}
	}
	// Backfill conversation_id for memories from their source tasks.
	_, _ = tx.ExecContext(ctx, `UPDATE memories SET conversation_id=(SELECT t.conversation_id FROM tasks t WHERE t.id=memories.source_task_id) WHERE conversation_id='' AND source_task_id<>'' AND (SELECT t.conversation_id FROM tasks t WHERE t.id=memories.source_task_id)<>''`)

	mrows, err := tx.QueryContext(ctx, `SELECT id,title,content,search_text,aliases_json FROM memories`)
	if err != nil {
		return err
	}
	type fix struct{ id, text string }
	fixes := []fix{}
	for mrows.Next() {
		var id, title, content, current, aliasesJSON string
		if err = mrows.Scan(&id, &title, &content, &current, &aliasesJSON); err != nil {
			mrows.Close()
			return err
		}
		var aliases []string
		if err = json.Unmarshal([]byte(aliasesJSON), &aliases); err != nil {
			mrows.Close()
			return err
		}
		if want := SearchText(title, content, aliases...); want != current {
			fixes = append(fixes, fix{id, want})
		}
	}
	mrows.Close()
	for _, f := range fixes {
		if _, err = tx.ExecContext(ctx, `UPDATE memories SET search_text=? WHERE id=?`, f.text, f.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func parseSQLiteTime(v string) time.Time {
	if t, ok := storedTime(v); ok {
		return t
	}
	return time.Now().UTC() // legacy orphan backfill
}

func storedTime(v string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", "2006-01-02T15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", time.RFC3339Nano} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// RecentConversation identifies a navigable chat, not a task or a run.
type RecentConversation struct {
	ProjectID      string    `json:"project_id"`
	ProjectName    string    `json:"project_name"`
	ConversationID string    `json:"conversation_id"`
	EmployeeID     string    `json:"employee_id,omitempty"`
	Title          string    `json:"title"`
	Channel        string    `json:"channel"`
	ActivityAt     time.Time `json:"activity_at"`
}

// RecentConversations ranks both navigation scopes in one read snapshot. Members
// advance their project thread's clock, but cannot create a row without a root.
func (s *Store) RecentConversations(ctx context.Context) ([]RecentConversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recentConversationsLocked(ctx, false, 50, "")
}
func (s *Store) recentConversationsLocked(ctx context.Context, status bool, limit int, sidebar string) ([]RecentConversation, error) {
	query := `WITH recent(project_id,conversation_id,employee_id,title,channel,activity) AS (
		SELECT c.project_id,c.id,coalesce(f.employee_id,''),c.title,'project',` + projectActivity + `
		FROM conversations c
		LEFT JOIN conversation_forks f ON f.conversation_id=c.id
		WHERE c.archived=0 AND (c.project_id NOT GLOB 'direct_*' OR f.conversation_id IS NOT NULL)
		AND NOT EXISTS (SELECT 1 FROM loop_jobs j WHERE j.conversation_id=c.id AND NOT (? AND (j.current_task_id<>'' OR j.attention_task_id<>'')))
		AND ` + hasProjectRoot + `
		UNION ALL
		SELECT t.project_id,'',e.id,e.name,'direct',max(` + taskActivity + `)
		FROM tasks t JOIN employees e ON e.id=t.assigned_employee_id
		WHERE t.channel='direct' AND t.parent_id='' AND t.conversation_id='' AND t.mode='direct'
		GROUP BY t.project_id,t.assigned_employee_id
	)
	SELECT p.id,p.name,r.conversation_id,r.employee_id,r.title,r.channel,r.activity
	FROM recent r JOIN projects p ON p.id=r.project_id
	WHERE p.id NOT GLOB 'direct_*' OR p.default_employee_id=r.employee_id
	ORDER BY r.activity DESC,p.id,r.channel,r.conversation_id,r.employee_id LIMIT ?`
	args := []any{status, limit}
	if sidebar != "" {
		query = `WITH first_page AS (` + query + `)
 SELECT * FROM first_page UNION ALL
 SELECT p.id,p.name,c.id,coalesce(f.employee_id,''),c.title,'project',` + projectActivity + `
 FROM conversations c JOIN projects p ON p.id=c.project_id
 LEFT JOIN conversation_forks f ON f.conversation_id=c.id
 WHERE c.project_id=? AND c.archived=0
 AND (p.id NOT GLOB 'direct_*' OR p.default_employee_id=f.employee_id)
 AND NOT EXISTS (SELECT 1 FROM loop_jobs j WHERE j.conversation_id=c.id)
 AND NOT EXISTS (SELECT 1 FROM first_page a WHERE a.id=p.id AND a.conversation_id=c.id AND a.channel='project')
 AND ` + hasProjectRoot + `
 ORDER BY 7 DESC,1,6,3,4`
		args = append(args, sidebar)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecentConversation{}
	for rows.Next() {
		var r RecentConversation
		var activity string
		if err := rows.Scan(&r.ProjectID, &r.ProjectName, &r.ConversationID, &r.EmployeeID, &r.Title, &r.Channel, &activity); err != nil {
			return nil, err
		}
		var ok bool
		if r.ActivityAt, ok = storedTime(activity); !ok {
			return nil, errors.New("invalid stored conversation activity time")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListConversations(ctx context.Context, projectID string, archived bool) ([]core.Conversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listConversationsLocked(ctx, projectID, archived)
}

type ConversationActivity struct {
	core.Conversation
	RunningCount int `json:"running_count"`
	CleanupCount int `json:"cleanup_count"`
}

func (s *Store) ListConversationsWithActivity(ctx context.Context, projectID string, archived bool) ([]ConversationActivity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.listConversationsLocked(ctx, projectID, archived)
	if err != nil {
		return nil, err
	}
	out := make([]ConversationActivity, len(list))
	byID := make(map[string]*ConversationActivity, len(list))
	for i, c := range list {
		out[i].Conversation = c
		out[i].RunningCount = c.ActiveCount
		byID[c.ID] = &out[i]
	}
	rows, err := s.db.QueryContext(ctx, chatCleanup+`SELECT t.conversation_id,count(*),sum(t.status IN ('pending','running')) FROM cleanup c JOIN tasks t ON t.id=c.id WHERE t.channel='project' GROUP BY t.conversation_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var count, active int
		if err := rows.Scan(&id, &count, &active); err != nil {
			return nil, err
		}
		if c := byID[id]; c != nil {
			c.CleanupCount = count
			c.RunningCount -= active
		}
	}
	return out, rows.Err()
}

func (s *Store) listConversationsLocked(ctx context.Context, projectID string, archived bool) ([]core.Conversation, error) {
	flag := 0
	if archived {
		flag = 1
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+conversationColumns+conversationStats+` FROM conversations c WHERE c.project_id=? AND c.archived=? ORDER BY `+conversationOrder+` LIMIT 200`, projectID, flag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Conversation{}
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) GetConversation(ctx context.Context, id string) (*core.Conversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, err := scanConversation(s.db.QueryRowContext(ctx, `SELECT `+conversationColumns+conversationStats+` FROM conversations c WHERE c.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// CreateConversation reuses an existing empty conversation instead of piling up blanks.
func (s *Store) CreateConversation(ctx context.Context, projectID, title string) (*core.Conversation, error) {
	title = strings.TrimSpace(title)
	if utf8.RuneCountInString(title) > 120 {
		return nil, errors.New("conversation title exceeds 120 characters")
	}
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id=?`, projectID).Scan(&n); err != nil || n != 1 {
		s.mu.Unlock()
		return nil, errors.Join(errors.New("project not found"), err)
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT c.id FROM conversations c WHERE c.project_id=? AND c.archived=0 AND c.title_source='default' AND c.title='' AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.conversation_id=c.id) AND NOT EXISTS (SELECT 1 FROM conversation_model_settings m WHERE m.conversation_id=c.id AND m.models_json<>'{}')
 AND NOT EXISTS(SELECT 1 FROM conversation_execution x WHERE x.conversation_id=c.id)
 AND NOT EXISTS(SELECT 1 FROM execution_bindings b WHERE b.project_id=c.project_id AND b.conversation_id=c.id AND b.state<>'removed')
 ORDER BY c.updated_at DESC LIMIT 1`, projectID).Scan(&id)
	now := time.Now().UTC()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		source := core.TitleSourceDefault
		if title != "" {
			source = core.TitleSourceManual
		}
		id, err = newConversationTx(ctx, tx, projectID, title, source, now)
	case err == nil:
		if title != "" {
			_, err = tx.ExecContext(ctx, `UPDATE conversations SET title=?,title_source='manual',updated_at=? WHERE id=?`, title, now, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE conversations SET updated_at=? WHERE id=?`, now, id)
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.GetConversation(ctx, id)
}

// UpdateConversation renames (manual titles always win) or archives/restores a thread.
// A conversation with live work cannot be archived; history is never deleted.
func (s *Store) UpdateConversation(ctx context.Context, id, projectID string, title *string, archived *bool) (*core.Conversation, error) {
	c, err := s.GetConversation(ctx, id)
	if err != nil {
		return nil, err
	}
	if c == nil || c.ProjectID != projectID {
		return nil, ErrConversationNotFound
	}
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if title != nil {
		value := strings.Join(strings.Fields(*title), " ")
		if value == "" || utf8.RuneCountInString(value) > 120 {
			s.mu.Unlock()
			return nil, errors.New("conversation title must be 1-120 characters")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE conversations SET title=?,title_source='manual' WHERE id=?`, value, id); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	if archived != nil {
		if *archived {
			var activeLoops int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM loop_jobs WHERE conversation_id=? AND status='active'`, id).Scan(&activeLoops); err != nil || activeLoops > 0 {
				s.mu.Unlock()
				return nil, errors.Join(ErrHistoryBusy, err)
			}
			var live int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE conversation_id=? AND status IN ('pending','running')`, id).Scan(&live); err != nil || live > 0 {
				s.mu.Unlock()
				return nil, errors.Join(errors.New("stop this conversation's running work before archiving"), err)
			}
		}
		flag := 0
		if *archived {
			flag = 1
		}
		if _, err = tx.ExecContext(ctx, `UPDATE conversations SET archived=?,updated_at=? WHERE id=?`, flag, now, id); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	err = tx.Commit()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.GetConversation(ctx, id)
}

// PriorTurn is a compact earlier request of the same conversation.
type PriorTurn struct {
	TaskID      string          `json:"task_id"`
	Request     string          `json:"request"`
	Status      core.TaskStatus `json:"status"`
	Outcome     string          `json:"outcome,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	Description string          `json:"-"`
}

// PriorTurns lists earlier settled root requests of the task's conversation, newest
// first: the project thread for project chat, or this Bot's direct chat.
func (s *Store) PriorTurns(ctx context.Context, t *core.Task, limit int) ([]PriorTurn, error) {
	if t.ParentID != "" || limit <= 0 {
		return nil, nil
	}
	where, args := `channel='project' AND conversation_id=?`, []any{t.ConversationID}
	if t.Channel == core.ChannelDirect {
		where, args = `channel='direct' AND assigned_employee_id=?`, []any{t.AssignedEmployeeID}
	} else if t.ConversationID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	args = append([]any{t.ProjectID, t.ID, t.CreatedAt, t.CreatedAt, t.ID}, args...)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT id,title,description,status,result_summary,created_at FROM tasks WHERE project_id=? AND parent_id='' AND id<>? AND (created_at<? OR (created_at=? AND id<?)) AND status IN ('completed','failed','cancelled','interrupted') AND `+where+` ORDER BY created_at DESC,id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PriorTurn{}
	for rows.Next() {
		var p PriorTurn
		if err = rows.Scan(&p.TaskID, &p.Request, &p.Description, &p.Status, &p.Outcome, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

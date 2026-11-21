package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// History search is a user-facing read, never an agent memory/retrieval tool.
// Read authoritative task text and the latest terminal reply, not tool events,
// thinking, prompts, private Pi JSONL or a second copy of chat history.
const historyScanLimit = 250
const historyHitLimit = 20

var ErrHistoryQuery = errors.New("search query must contain 1–200 characters")

type HistoryHit struct {
	TaskID         string `json:"task_id"`
	ProjectID      string `json:"project_id"`
	ProjectName    string `json:"project_name"`
	ConversationID string `json:"conversation_id"`
	Conversation   string `json:"conversation_title"`
	Channel        string `json:"channel"`
	EmployeeID     string `json:"employee_id"`
	EmployeeName   string `json:"employee_name"`
	Title          string `json:"title"`
	Source         string `json:"source"`
	Snippet        string `json:"snippet"`
	Archived       bool   `json:"archived"`
	LoopID         string `json:"loop_id"`
}

type HistoryPage struct {
	Hits       []HistoryHit `json:"hits"`
	NextBefore int64        `json:"next_before"`
	Scanned    int          `json:"scanned"`
}

func historySnippet(text, query string) string {
	// Unicode simple lowercase preserves rune positions (including CJK/emoji).
	folded := strings.ToLower(text)
	index := strings.Index(folded, query)
	if index < 0 {
		return ""
	}
	at := utf8.RuneCountInString(folded[:index])
	runes, needle := []rune(text), []rune(query)
	start := max(0, at-70)
	end := min(len(runes), max(start+240, at+len(needle)+30))
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// A cursor bounds work, not just returned hits: sparse queries can return an
// empty page with next_before. The caller explicitly continues into older tasks.
// rowid order is stable under new writes and does not rely on mutable updated_at.
func (s *Store) SearchHistory(ctx context.Context, query, projectID string, before int64) (*HistoryPage, error) {
	query = strings.TrimSpace(query)
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200 || before < 0 {
		return nil, ErrHistoryQuery
	}
	query = strings.ToLower(query)
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT t.rowid,t.id,t.project_id,p.name,t.conversation_id,
		COALESCE(c.title,''),t.channel,t.assigned_employee_id,COALESCE(e.name,''),t.title,
		COALESCE(c.archived,0),COALESCE(j.id,''),t.parent_id,t.description,t.result_summary,
		(SELECT CASE WHEN json_valid(ev.payload) AND json_type(ev.payload,'$.reply')='text'
			THEN json_extract(ev.payload,'$.reply') END FROM events ev WHERE ev.task_id=t.id
			AND ev.type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY ev.id DESC LIMIT 1),
		CASE WHEN t.parent_id='' THEN COALESCE((SELECT group_concat(message,char(10)) FROM steer_messages WHERE task_id=t.id),'') ELSE '' END
		FROM tasks t JOIN projects p ON p.id=t.project_id
		LEFT JOIN conversations c ON c.id=t.conversation_id AND c.project_id=t.project_id
		LEFT JOIN employees e ON e.id=t.assigned_employee_id
		LEFT JOIN loop_jobs j ON j.conversation_id=c.id
		WHERE (?='' OR t.project_id=?) AND (?=0 OR t.rowid<?)
		ORDER BY t.rowid DESC LIMIT ?`, projectID, projectID, before, before, historyScanLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &HistoryPage{Hits: []HistoryHit{}}
	var last int64
	bytesRead := 0
	for rows.Next() {
		if page.Scanned >= historyScanLimit || len(page.Hits) >= historyHitLimit || bytesRead >= 8<<20 {
			page.NextBefore = last
			break
		}
		var hit HistoryHit
		var rowID int64
		var parent, description, summary, steer string
		var reply sql.NullString
		if err = rows.Scan(&rowID, &hit.TaskID, &hit.ProjectID, &hit.ProjectName, &hit.ConversationID, &hit.Conversation, &hit.Channel, &hit.EmployeeID, &hit.EmployeeName, &hit.Title, &hit.Archived, &hit.LoopID, &parent, &description, &summary, &reply, &steer); err != nil {
			return nil, err
		}
		last = rowID
		page.Scanned++
		bytesRead += len(description) + len(summary) + len(reply.String) + len(steer)
		candidates := []struct{ source, text string }{}
		if parent == "" {
			candidates = append(candidates, struct{ source, text string }{"user", hit.Title + "\n" + description}, struct{ source, text string }{"steer", steer})
		}
		if reply.Valid {
			candidates = append(candidates, struct{ source, text string }{"reply", reply.String})
		} else {
			candidates = append(candidates, struct{ source, text string }{"summary", summary})
		}
		for _, candidate := range candidates {
			if hit.Snippet = historySnippet(candidate.text, query); hit.Snippet != "" {
				hit.Source = candidate.source
				page.Hits = append(page.Hits, hit)
				break
			}
		}
	}
	return page, rows.Err()
}

package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

const MaxSemanticMemoryCandidates = 256

// SemanticMemoryCandidates does not use a keyword prefilter: zero overlap is
// the case this lane is meant to fix. Authorization precedes every text read.
// Over the capacity it returns no candidates, not a misleading partial top K.
func (s *Store) SemanticMemoryCandidates(ctx context.Context, t *core.Task) ([]core.MemoryEntry, error) {
	if _, err := s.memoryTask(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE verification IN ('validated','recorded') AND (`+taskMemoryScopeSQL+`) ORDER BY id LIMIT ?`, append(scopeArgs(t.ProjectID, t.AssignedEmployeeID, t.ID), MaxSemanticMemoryCandidates+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.MemoryEntry
	count := 0
	for rows.Next() {
		count++
		if count > MaxSemanticMemoryCandidates {
			return nil, nil
		}
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		if runtimeMemoryTextSafe(m) {
			out = append(out, *m)
		}
	}
	return out, rows.Err()
}

func AllowsSemanticMemoryQuery(query string) bool {
	q := strings.ToLower(strings.Trim(strings.TrimSpace(query), "。.!！?？"))
	switch q {
	case "继续", "继续吧", "好的", "问题", "方法", "继续处理", "continue", "go on", "ok", "okay", "yes":
		return false
	}
	return utf8.ValidString(q) && !memorySecret.MatchString(query) && len(memoryQueryTokens(q)) != 0
}

// StrongMemoryLiteral never invents lexical evidence for a semantic result.
// Keep the existing rank order if any admitted row has the actual query phrase
// at word boundaries (technical symbols belong to a word). An explicit Han
// alias can also match the query after removing conversational filler.
func StrongMemoryLiteral(m core.MemoryEntry, query string) bool {
	if m.Retrieval == nil || m.Retrieval.Method != "keyword" {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	for _, field := range append([]string{m.Title, m.Content}, m.Aliases...) {
		if containsMemoryLiteral(strings.ToLower(field), q) {
			return true
		}
	}
	compact := strings.Join(strings.Fields(memoryQuestionWords.Replace(q)), "")
	if compact == "" || strings.IndexFunc(compact, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) >= 0 {
		return false
	}
	for _, alias := range m.Aliases {
		if strings.Join(strings.Fields(alias), "") == compact {
			return true
		}
	}
	return false
}

func containsMemoryLiteral(field, q string) bool { return memoryLiteralIndex(field, q, false) >= 0 }
func memoryLiteralIndex(field, q string, prose bool) int {
	if q == "" {
		return -1
	}
	first, _ := utf8.DecodeRuneInString(q)
	last, _ := utf8.DecodeLastRuneInString(q)
	isWord := func(r rune) bool {
		return !unicode.Is(unicode.Han, r) && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./+#-", r))
	}
	for start := 0; start+len(q) <= len(field); {
		i := strings.Index(field[start:], q)
		if i < 0 {
			break
		}
		i += start
		end := i + len(q)
		before, _ := utf8.DecodeLastRuneInString(field[:i])
		after, _ := utf8.DecodeRuneInString(field[end:])
		if prose && after == '.' {
			following, _ := utf8.DecodeRuneInString(field[end+1:])
			if following == 0 || unicode.IsSpace(following) {
				after = ' '
			}
		}
		if (!isWord(first) || !isWord(before)) && (!isWord(last) || !isWord(after)) {
			return i
		}
		start = i + len(q)
	}
	return -1
}

func runtimeMemoryTextSafe(m *core.MemoryEntry) bool {
	if !safeSummary(m.Summary) || !utf8.ValidString(m.Title) || !utf8.ValidString(m.Content) || !utf8.ValidString(m.Evidence) || utf8.RuneCountInString(m.Content) > MaxMemoryChars || memorySecret.MatchString(m.Title+"\n"+m.Content+"\n"+m.Evidence) {
		return false
	}
	_, err := normalizeMemoryAliases(m.Aliases)
	return err == nil
}

func (s *Store) memoryTask(ctx context.Context, projectID, employeeID, taskID string) (*core.Task, error) {
	if projectID == "" || employeeID == "" || taskID == "" {
		return nil, errors.New("project, employee and task owners required")
	}
	task, err := s.GetTaskIdentity(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task == nil || task.ProjectID != projectID || task.AssignedEmployeeID != employeeID {
		return nil, errors.New("memory search owner mismatch")
	}
	return task, nil
}

func (s *Store) SearchTaskMemories(ctx context.Context, projectID, employeeID, taskID, query string, limit int) ([]core.MemoryEntry, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("specific memory query required")
	}
	task, err := s.memoryTask(ctx, projectID, employeeID, taskID)
	if err != nil {
		return nil, err
	}
	return s.searchMemoriesInContext(ctx, taskMemoryScopeSQL, query, task.ConversationID, projectID, limit, scopeArgs(projectID, employeeID, taskID)...)
}

// SearchStartupMemories applies narrower automatic eligibility before ranking or
// limiting. Neither different environments nor an already offered rev use a slot.
func (s *Store) SearchStartupMemories(ctx context.Context, projectID, employeeID, taskID, env, query string, pins map[string]int) ([]core.MemoryEntry, error) {
	if env == "" || env == "no-workspace" || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	task, err := s.memoryTask(ctx, projectID, employeeID, taskID)
	if err != nil {
		return nil, err
	}
	where := `project_id=? AND source_environment=? AND (scope='project' OR (scope='employee' AND employee_id=?) OR (scope='task' AND task_id=?))`
	args := []any{projectID, env, employeeID, taskID}
	if len(pins) > 0 {
		encoded, err := json.Marshal(pins)
		if err != nil {
			return nil, err
		}
		where += ` AND NOT EXISTS (SELECT 1 FROM json_each(?) AS pin WHERE pin.key=memories.id AND pin.value=memories.revision)`
		args = append(args, string(encoded))
	}
	return s.searchMemoriesInContext(ctx, where, query, task.ConversationID, projectID, 100, args...)
}

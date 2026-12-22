package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
)

var (
	pullRequestURL    = regexp.MustCompile(`https://[A-Za-z0-9.-]+(?::[0-9]+)?/[A-Za-z0-9-]+/[A-Za-z0-9._-]+/pull/[1-9][0-9]*`)
	pullRequestCreate = regexp.MustCompile(`\bgh\s+pr\s+create\b`)
)

// ChatPullRequest returns what ties a chat to a pull request: the URL printed by
// its Bots' latest successful `gh pr create`, and the local branch its separate
// workspace was last turned into. Either may be empty. employeeID selects that
// Bot's direct chat; otherwise conversationID names a project conversation.
func (s *Store) ChatPullRequest(ctx context.Context, projectID, conversationID, employeeID string) (url, branch string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	where, args := `t.conversation_id=? AND t.channel='project'`, []any{conversationID, projectID}
	if employeeID != "" {
		where, args = `t.channel='direct' AND t.assigned_employee_id=?`, []any{employeeID, projectID}
	} else if conversationID == "" {
		return "", "", nil
	}
	// Only a command that created the pull request counts: replies and other
	// output also mention pull requests the chat merely read about.
	rows, err := s.db.QueryContext(ctx, `SELECT json_extract(e.payload,'$.result'),
		coalesce((SELECT json_extract(b.payload,'$.args.command') FROM events b WHERE b.task_id=e.task_id AND b.type='tool_execution_start' AND b.id<e.id
			AND json_valid(b.payload) AND json_extract(b.payload,'$.toolCallId')=json_extract(e.payload,'$.toolCallId') ORDER BY b.id DESC LIMIT 1),'')
		FROM tasks t CROSS JOIN events e WHERE `+where+` AND t.project_id=? AND e.task_id=t.id AND e.type='tool_execution_end'
		AND instr(e.payload,'/pull/')>0 AND json_valid(e.payload) AND json_extract(e.payload,'$.toolName') IN ('bash','powershell')
		AND NOT coalesce(json_extract(e.payload,'$.isError'),0) ORDER BY e.id DESC LIMIT 100`, args...)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	for rows.Next() && url == "" {
		var result, command sql.NullString
		if err = rows.Scan(&result, &command); err != nil {
			return "", "", err
		}
		if pullRequestCreate.MatchString(command.String) {
			if found := pullRequestURL.FindAllString(result.String, -1); len(found) > 0 {
				url = found[len(found)-1] // gh prints the new pull request last
			}
		}
	}
	if err = rows.Err(); err != nil {
		return "", "", err
	}
	rows.Close()
	if employeeID != "" {
		return url, "", nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(json_extract(result_json,'$.branch_name'),'') FROM execution_operations
		WHERE project_id=? AND conversation_id=? AND action='branch' AND state='committed' AND json_valid(result_json) ORDER BY created_at DESC LIMIT 1`, projectID, conversationID).Scan(&branch)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if strings.HasPrefix(branch, "-") {
		branch = ""
	}
	return url, branch, err
}

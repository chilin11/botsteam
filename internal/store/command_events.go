package store

import (
	"context"
	"encoding/json"
	"slices"

	"botsteam/internal/core"
)

// CommandEvent projects only shell metadata. Never return stdout, full tool
// results, Run prompts or SSH authority/credential information to a caller.
type CommandEvent struct {
	ID                                int64  `json:"-"`
	Kind, RunID, RunStatus, Transport string `json:"-"`
	Tool                              string `json:"toolName"`
	CallID                            string `json:"toolCallId"`
	Args                              struct {
		Command string          `json:"command"`
		Path    string          `json:"path"`
		Action  string          `json:"action"`
		URL     json.RawMessage `json:"url"`
	} `json:"args"`
	CommandTruncated bool     `json:"commandTruncated"`
	IsError          bool     `json:"isError"`
	Unconfirmed      bool     `json:"outcomeUnconfirmed"`
	BackgroundExit   *int     `json:"-"`
	ExitCode         *int     `json:"exitCode"`
	WallSeconds      *float64 `json:"wallTimeSeconds"`
}

// RecentCommandEvents uses the durable, ordered execution stream, not just the
// last attempt's in-memory state. SSH Runs reserve their execution before any
// tools start, including when the model process itself runs on the local Mac.
func (s *Store) RecentCommandEvents(ctx context.Context, t *core.Task) ([]CommandEvent, int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	const limit = 32
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.type,r.id,r.status,CASE WHEN x.run_id IS NULL THEN 'local' ELSE 'ssh' END,e.payload,
		CASE WHEN e.type='tool_execution_end' AND json_extract(e.payload,'$.background')=1 AND json_extract(e.payload,'$.toolName')='bash'
		THEN (SELECT j.exit_code FROM command_jobs j WHERE j.task_id=e.task_id AND j.run_id=r.id AND j.tool_call_id=json_extract(e.payload,'$.toolCallId')
		 AND j.background=1 AND ((j.state='exited' AND j.exit_code=0) OR (j.state='failed' AND j.exit_code<>0))) END
		FROM events e JOIN runs r ON r.id=e.run_id AND r.task_id=e.task_id LEFT JOIN remote_executions x ON x.run_id=r.id
		WHERE e.task_id=? AND e.type IN ('tool_execution_start','tool_execution_end')
		AND CASE WHEN json_valid(e.payload) THEN json_extract(e.payload,'$.toolName') END IN ('bash','powershell')
		ORDER BY e.id DESC LIMIT ?`, t.ID, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	var events []CommandEvent
	var truncated bool
	for rows.Next() {
		if len(events) == limit {
			truncated = true
			break
		}
		var ev CommandEvent
		var raw string
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.RunID, &ev.RunStatus, &ev.Transport, &raw, &ev.BackgroundExit); err != nil {
			return nil, 0, false, err
		}
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	rows.Close()
	if len(events) == 0 {
		return nil, 0, false, nil
	}
	slices.Reverse(events)
	// Completion order only. Observe later writes in the same chat/legacy team;
	// lack of such a row cannot rule out a shell, another chat or outside changes.
	var lastWrite int64
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(max(e.id),0) FROM tasks w JOIN events e ON e.task_id=w.id
		WHERE w.project_id=? AND w.channel=? AND (w.id=? OR (?<>'' AND w.conversation_id=?) OR
		(?='' AND w.conversation_id='' AND (w.parent_id=? OR (?<>'' AND (w.parent_id=? OR w.id=?)))))
		AND e.id>? AND e.type='tool_execution_end' AND CASE WHEN json_valid(e.payload) THEN
		 (json_extract(e.payload,'$.toolName') IN ('edit','write','apply_patch') AND json_extract(e.payload,'$.isError')=0
		 OR json_extract(e.payload,'$.toolName')='apply_patch' AND json_array_length(e.payload,'$.changedPaths')>0)
		 AND coalesce(json_extract(e.payload,'$.outcomeUnconfirmed'),0)=0 END`,
		t.ProjectID, t.Channel, t.ID, t.ConversationID, t.ConversationID, t.ConversationID, t.ID, t.ParentID, t.ParentID, t.ParentID, events[0].ID).Scan(&lastWrite)
	return events, lastWrite, truncated, err
}

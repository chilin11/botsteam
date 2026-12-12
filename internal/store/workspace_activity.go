package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
)

type WorkspaceActivityRow struct {
	TaskID          string
	ConversationID  string
	Status          core.TaskStatus
	HasChangedFiles bool
}

// WorkspaceActivity reads the current output handoff, never the assignment's
// input handoff. Missing output and JSON null (a nil ChangedFiles slice written
// by saveHandoffTx) are normal. Corrupt metadata cannot certify a safe restore.
func (s *Store) WorkspaceActivity(ctx context.Context, project string) ([]WorkspaceActivityRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.conversation_id,t.status,h.changed_files_json
 FROM tasks t LEFT JOIN handoffs h ON h.task_id=t.id WHERE t.project_id=?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceActivityRow
	for rows.Next() {
		var row WorkspaceActivityRow
		var raw sql.NullString
		if err := rows.Scan(&row.TaskID, &row.ConversationID, &row.Status, &raw); err != nil {
			return nil, err
		}
		if raw.Valid && raw.String != "[]" && raw.String != "null" {
			var files []string
			if !utf8.ValidString(raw.String) || json.Unmarshal([]byte(raw.String), &files) != nil {
				return nil, errors.New("invalid workspace handoff change list")
			}
			for _, file := range files {
				if strings.TrimSpace(file) == "" {
					return nil, errors.New("invalid workspace handoff change path")
				}
			}
			row.HasChangedFiles = len(files) > 0
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

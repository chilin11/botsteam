package store

import (
	"context"
	"strings"

	"botsteam/internal/core"
)

// EarlierDirectTurns reads durable root-turn order, including team roots in a
// project conversation. Terminal tasks remain fences until cleanup finishes.
func (s *Store) EarlierDirectTurns(ctx context.Context, task *core.Task, liveIDs []string) ([]string, error) {
	if task == nil || task.ParentID != "" || (task.Channel == core.ChannelDirect && task.Mode != core.ModeDirect) {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT p.id FROM tasks p JOIN tasks c ON c.id=?
		WHERE p.project_id=c.project_id AND p.channel=c.channel AND p.parent_id=''
		AND ((c.channel='direct' AND p.mode='direct' AND p.assigned_employee_id=c.assigned_employee_id)
		OR (c.channel='project' AND c.conversation_id<>'' AND p.conversation_id=c.conversation_id))
		AND (p.created_at<c.created_at OR (p.created_at=c.created_at AND p.id<c.id))
		AND (p.status IN ('pending','running')`
	args := []any{task.ID}
	if len(liveIDs) > 0 {
		query += ` OR p.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(liveIDs)), ",") + `)`
		for _, id := range liveIDs {
			args = append(args, id)
		}
	}
	query += `) ORDER BY p.created_at,p.id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

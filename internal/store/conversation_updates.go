package store

import (
	"context"

	"botsteam/internal/core"
)

// Live-only page. Keep IDs (to advance past unrelated traffic) and event kind,
// but do not fetch another chat's transcript, tool payload or run identity.
// TaskID=="" is an internal invalidation candidate, never a wire event.
func (s *Store) ListConversationUpdates(ctx context.Context, projectID, conversationID string, after int64, limit int) ([]core.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, CASE WHEN t.conversation_id=? THEN e.task_id ELSE '' END,
 CASE WHEN t.conversation_id=? THEN e.run_id ELSE '' END, e.type, CASE WHEN t.conversation_id=? THEN e.payload ELSE '' END,e.created_at
 FROM events e JOIN tasks t ON t.id=e.task_id WHERE t.project_id=? AND e.id>? ORDER BY e.id LIMIT ?`, conversationID, conversationID, conversationID, projectID, after, min(max(limit, 1), 1000))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []core.Event
	for rows.Next() {
		var e core.Event
		if err = rows.Scan(&e.ID, &e.TaskID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

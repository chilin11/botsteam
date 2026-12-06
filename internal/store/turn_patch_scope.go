package store

import "context"

// TurnPatchScope authorizes a UI lookup in one query, reading IDs only. A
// member lookup includes only itself; a turn lookup also includes its direct
// children in the same project. Removed/moved tasks cannot expose old receipts.
func (s *Store) TurnPatchScope(ctx context.Context, projectID, taskID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE id=? AND project_id=?
 UNION ALL SELECT c.id FROM tasks c JOIN tasks p ON p.id=c.parent_id AND p.project_id=c.project_id
 WHERE p.id=? AND p.project_id=? AND p.parent_id='' LIMIT 33`, taskID, projectID, taskID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

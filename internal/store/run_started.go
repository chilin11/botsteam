package store

import "context"

// TaskStartedPi reports whether any Run of taskID confirmed Pi startup (a recorded
// effective model) or settled. Runs that failed or were stopped before startup
// confirmation sent no prompt, so they cannot own conversation history.
func (s *Store) TaskStartedPi(ctx context.Context, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var started bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE task_id=? AND (effective_model<>'' OR status=?))`, taskID, "settled").Scan(&started)
	return started, err
}

// TaskSentPrompt reports whether any Run of taskID recorded run_prompt_input,
// which is emitted before a prompt is handed to Pi. Without it Pi never received
// the turn (e.g. stopped during pre-prompt compaction) and wrote no history.
func (s *Store) TaskSentPrompt(ctx context.Context, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sent bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE task_id=? AND type='run_prompt_input')`, taskID).Scan(&sent)
	return sent, err
}

// TaskRunModels lists the distinct requested and confirmed model IDs recorded by
// taskID's Runs, oldest first. It is read-only history lookup data.
func (s *Store) TaskRunModels(ctx context.Context, taskID string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT model_id,effective_model FROM runs WHERE task_id=? ORDER BY started_at,id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	seen := map[string]bool{}
	for rows.Next() {
		var requested, effective string
		if err = rows.Scan(&requested, &effective); err != nil {
			return nil, err
		}
		for _, model := range []string{requested, effective} {
			if model != "" && !seen[model] {
				seen[model] = true
				out = append(out, model)
			}
		}
	}
	return out, rows.Err()
}

func (s *Store) PiLeaderReentry(ctx context.Context, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var reentry bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE parent_id=?) OR EXISTS(SELECT 1 FROM runs WHERE task_id=? AND status='aborted')`, taskID, taskID).Scan(&reentry)
	return reentry, err
}

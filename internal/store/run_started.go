package store

import (
	"context"
	"encoding/json"
)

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

// TaskSentPrompt requires a runtime acknowledgement. An attempted write is
// neither an acknowledgement nor proof of non-delivery.
func (s *Store) TaskSentPrompt(ctx context.Context, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sent bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE task_id=? AND type IN ('run_prompt_accepted','memory_boundary'))`, taskID).Scan(&sent)
	return sent, err
}

type RejectedPrompt struct {
	PreviousTask string `json:"previous_task"`
	History      string `json:"history_sha256"`
}

// UnsentTurn permits skipping a turn with no write attempt or one explicit
// preflight rejection after clean shutdown. Legacy attempts, conflicting
// evidence and lost acknowledgements are deliberately not recoverable.
func (s *Store) UnsentTurn(ctx context.Context, taskID string) (bool, RejectedPrompt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var proof RejectedPrompt
	rows, err := s.db.QueryContext(ctx, `SELECT run_id,type,
  CASE WHEN type IN ('run_prompt_rejected','run_compaction_verified','compaction_start') THEN payload ELSE '' END
  FROM events WHERE task_id=? AND type IN ('run_prompt_input','run_prompt_accepted','run_prompt_rejected',
  'run_execution_started','run_compaction_verified','compaction_start','memory_boundary','tool_execution_start',
  'tool_execution_end','assistant_message_start','assistant_message_end','text_delta','thinking_delta',
  'auto_retry_start','auto_retry_end','agent_settled') ORDER BY id`, taskID)
	if err != nil {
		return false, proof, err
	}
	defer rows.Close()
	var attempted, compact string
	for rows.Next() {
		var run, kind, payload string
		if err := rows.Scan(&run, &kind, &payload); err != nil {
			return false, proof, err
		}
		switch kind {
		case "compaction_start":
			var event struct{ Engine, Trigger string }
			if json.Unmarshal([]byte(payload), &event) != nil {
				return false, proof, nil
			}
			if event.Engine == "antigravity" || run == "" {
				continue
			}
			if event.Engine != "pi" || event.Trigger != "threshold" || compact != "" || attempted != "" {
				return false, proof, nil
			}
			compact = run
		case "run_prompt_input":
			if attempted != "" || run == "" || proof.History != "" || compact != "" && compact != run {
				return false, proof, nil
			}
			attempted = run
		case "run_prompt_rejected", "run_compaction_verified":
			if kind == "run_prompt_rejected" && (attempted == "" || run != attempted) || kind == "run_compaction_verified" && (attempted != "" || compact == "" || run != compact) {
				return false, proof, nil
			}
			if proof.History != "" || json.Unmarshal([]byte(payload), &proof) != nil || proof.PreviousTask == "" || proof.History == "" {
				return false, proof, nil
			}
		default:
			return false, proof, nil
		}
	}
	return attempted == "" && compact == "" || proof.History != "", proof, rows.Err()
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

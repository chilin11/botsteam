package engine

import (
	"context"
	"encoding/json"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func (e *Engine) GetTurnUsage(ctx context.Context, id string) (*core.TurnUsage, error) {
	u, err := e.store.TurnUsage(ctx, id)
	if err != nil || !u.Ready {
		return u, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, task := range u.TaskIDs {
		if _, live := e.jobs[task]; live {
			return &core.TurnUsage{TaskID: u.TaskID, ProjectID: u.ProjectID}, nil
		}
	}
	return u, nil
}

// GetConversationUsage sums the settled rounds of the conversation owning root
// task id. A round whose jobs are still draining is counted as live, not summed.
func (e *Engine) GetConversationUsage(ctx context.Context, id string) (*core.ConversationUsage, error) {
	u, err := e.store.ConversationUsage(ctx, id)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	fenced := false
	for i := range u.Turns {
		if !u.Turns[i].Ready {
			continue
		}
		for _, task := range u.Turns[i].TaskIDs {
			if _, live := e.jobs[task]; live {
				u.Turns[i].Unsettle()
				fenced = true
				break
			}
		}
	}
	if fenced {
		u.Summarize()
	}
	return u, nil
}

// Scope is explicit so older cumulative session snapshots are never mistaken for
// run deltas. Missing/reset baselines are unknown instead of over-counting.
func (e *Engine) emitRunUsage(ctx context.Context, taskID, runID string, stats *piruntime.SessionStats, final bool) {
	if stats == nil {
		return
	}
	if raw, ok := e.baselines.Load(runID); ok {
		base, now := raw.(piruntime.TokenCounts), stats.Tokens
		if now.Input < base.Input || now.Output < base.Output || now.CacheRead < base.CacheRead || now.CacheWrite < base.CacheWrite {
			e.usageUncertain.Store(runID, true)
		}
	}
	scope := "run"
	if _, unknown := e.usageUncertain.Load(runID); unknown {
		scope = "unknown"
	}
	payload := struct {
		*piruntime.SessionStats
		Scope string `json:"usage_scope"`
		Final bool   `json:"usage_final"`
	}{e.runStats(runID, stats), scope, final}
	if raw, err := json.Marshal(payload); err == nil {
		_ = e.emit(ctx, taskID, runID, "context_usage", string(raw))
	}
}

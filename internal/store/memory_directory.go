package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"botsteam/internal/core"
)

const MemoryDirectoryBudget = 2048

type MemoryDirectoryOptions struct {
	Scope           core.MemoryScope `json:"scope,omitempty"`
	IncludeArchived bool             `json:"include_archived,omitempty"`
	Limit           int              `json:"limit,omitempty"`
	Offset          int              `json:"offset,omitempty"`
}
type MemoryDirectoryPage struct {
	Items      []MemoryDirectoryItem `json:"items"`
	HasMore    bool                  `json:"has_more"`
	NextOffset int                   `json:"next_offset"`
}
type MemoryDirectoryItem struct {
	MemoryRef
	Representation string                  `json:"representation,omitempty"`
	Scope          core.MemoryScope        `json:"scope,omitempty"`
	Kind           string                  `json:"kind,omitempty"`
	Verification   core.VerificationStatus `json:"verification,omitempty"`
	Title          string                  `json:"title,omitempty"`
	PinTier        core.MemoryPinTier      `json:"pin_tier,omitempty"`
	UpdatedAt      *time.Time              `json:"updated_at,omitempty"`
}

// Limit and offset apply to safe visible entries, not to raw SQL rows: hidden
// records must not produce empty pages or reveal counts through next_offset.
func (s *Store) ListTaskMemoryDirectory(ctx context.Context, projectID, employeeID, taskID string, opts MemoryDirectoryOptions) (MemoryDirectoryPage, error) {
	page := MemoryDirectoryPage{Items: []MemoryDirectoryItem{}, NextOffset: opts.Offset}
	switch opts.Scope {
	case "", core.ScopeEmployee, core.ScopeProject, core.ScopeTask, core.ScopeGlobal:
	default:
		return page, ErrMemoryInput
	}
	if opts.Limit == 0 {
		opts.Limit = 12
	}
	if opts.Limit < 1 || opts.Limit > 20 || opts.Offset < 0 {
		return page, ErrMemoryInput
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	conn, err := s.memoryProjectionConn(ctx)
	if err != nil {
		return page, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	policy, err := taskMemoryPolicy(ctx, tx, projectID, employeeID, taskID)
	if err != nil {
		return page, err
	}
	args := append([]any{projectID}, scopeArgs(projectID, employeeID, taskID)...)
	args = append(args, opts.IncludeArchived, opts.Scope, opts.Scope, policy.CrossProject, true, opts.Limit+1, opts.Offset)
	rows, err := tx.QueryContext(ctx, runtimeProjectionSQL+`(`+taskMemoryScopeSQL+`)
 AND (verification IN ('recorded','validated') OR (? AND verification='stale'))
 AND (?='' OR scope=?)`+runtimeFieldsSQL+`
 ORDER BY verification='stale', (pin_tier<>'' OR (scope='project' AND kind='core' AND verification='validated')) DESC,updated_at DESC,id LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRuntimeProjection(rows)
		if err != nil {
			return MemoryDirectoryPage{}, err
		}
		item := MemoryDirectoryItem{MemoryRef: MemoryRef{r.ID, r.Revision}}
		if r.opaque {
			item.Representation = MemoryRefOnly
		} else {
			item.Scope, item.Kind, item.Verification, item.Title, item.PinTier, item.UpdatedAt = r.Scope, r.Kind, r.Verification, r.Title, r.PinTier, &r.UpdatedAt
		}
		if len(page.Items) >= opts.Limit || !page.fit(item) {
			page.HasMore = true
			break
		}
	}
	if err := rows.Err(); err != nil {
		return MemoryDirectoryPage{}, err
	}
	return page, nil
}

// false is one byte longer than true; measuring before lookahead reserves it.
func (p *MemoryDirectoryPage) fit(item MemoryDirectoryItem) bool {
	trial := *p
	trial.NextOffset++
	trial.Items = append(p.Items, item)
	raw, err := json.Marshal(trial)
	if err != nil || len(raw) > MemoryDirectoryBudget {
		if len(p.Items) > 0 {
			return false
		}
		// JSON escaping can expand even a valid 512-byte title beyond one page.
		// Keep a usable reference rather than dropping the row or stalling a cursor.
		trial.Items[0] = MemoryDirectoryItem{MemoryRef: item.MemoryRef, Representation: MemoryRefOnly}
	}
	*p = trial
	return true
}

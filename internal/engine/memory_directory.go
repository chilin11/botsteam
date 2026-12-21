package engine

import (
	"context"
	"encoding/json"
	"errors"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// L1 is an index, not a memory_search receipt. The task passed by RuntimeTool
// (never a model parameter) determines all project and employee permissions.
func (e *Engine) listMemoryDirectory(ctx context.Context, t *core.Task, args json.RawMessage) (any, error) {
	var fields map[string]json.RawMessage
	if len(args) > 32*1024 || json.Unmarshal(args, &fields) != nil || fields == nil {
		return nil, store.ErrMemoryInput
	}
	opts := store.MemoryDirectoryOptions{Limit: 12}
	allowed := map[string]any{"scope": &opts.Scope, "include_archived": &opts.IncludeArchived, "limit": &opts.Limit, "offset": &opts.Offset}
	for k, v := range fields {
		target, ok := allowed[k]
		if !ok || string(v) == "null" || json.Unmarshal(v, target) != nil {
			return nil, store.ErrMemoryInput
		}
	}
	if opts.Limit < 1 || opts.Limit > 20 || opts.Offset < 0 || fields["scope"] != nil && opts.Scope == "" {
		return nil, store.ErrMemoryInput
	}
	page, err := e.store.ListTaskMemoryDirectory(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, opts)
	if err != nil {
		return nil, err
	}
	if b, err := json.Marshal(page); err != nil || len(b) > store.MemoryDirectoryBudget || page.HasMore && page.NextOffset <= opts.Offset {
		return nil, errors.New("memory directory unavailable")
	}
	return page, nil
}

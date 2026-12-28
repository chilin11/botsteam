package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/readbatch"
	"botsteam/internal/store"
)

// The Pi event pump and the delegation RPC run concurrently. Freeze only
// completed windows at dispatch, never a live map or the coordinator's text.
type dispatchReads struct {
	mu    sync.Mutex
	root  string
	reads deliveryReads
}

func (d *dispatchReads) record(kind, name, id string, failed, unknown bool, raw []byte) {
	write := name == "write" || name == "edit" || name == "apply_patch" || unknown
	if !write && name != "read" && name != "read_batch" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if write {
		d.reads = deliveryReads{}
		return
	}
	if !strings.Contains(id, "[bounded]") {
		d.reads.record(kind, name, id, failed, raw)
	}
}

type dispatchReadKey struct{}
type dispatchSnapshot struct {
	parent, project, root string
	reads                 deliveryReads
}

func (d *dispatchReads) freeze(ctx context.Context, parent *core.Task) context.Context {
	if d == nil || !filepath.IsAbs(d.root) {
		return ctx
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.reads.windows) == 0 {
		return ctx
	}
	windows := make(map[string][]readbatch.Range, len(d.reads.windows))
	for path, ranges := range d.reads.windows {
		windows[path] = slices.Clone(ranges)
	}
	return context.WithValue(ctx, dispatchReadKey{}, &dispatchSnapshot{parent.ID, parent.ProjectID, filepath.Clean(d.root), deliveryReads{windows: windows}})
}

func (e *Engine) dispatchContext(j *job, parent *core.Task) context.Context {
	if f := e.eventFence(j.runID); f != nil {
		return f.dispatch.freeze(j.ctx, parent)
	}
	return j.ctx
}

// Planning ends before approval, sometimes across a restart. Only the exact
// approved proposal Run is eligible, never an older draft or another turn.
func (e *Engine) approvedDispatchReads(ctx context.Context, draft store.Draft) deliveryReads {
	if draft.Run == "" {
		return deliveryReads{}
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	events, err := e.store.ApprovedPlanReads(ctx, draft)
	if err != nil {
		return deliveryReads{}
	}
	var d dispatchReads
	for _, ev := range events {
		var tool struct {
			ToolName, ToolCallID        string
			IsError, OutcomeUnconfirmed bool
		}
		raw := []byte(ev.Payload)
		if ctx.Err() != nil || json.Unmarshal(raw, &tool) != nil {
			return deliveryReads{}
		}
		d.record(ev.Type, tool.ToolName, tool.ToolCallID, tool.IsError || tool.OutcomeUnconfirmed, false, raw)
	}
	return deliveryReads{windows: d.reads.windows}
}

func dispatchHint(ctx context.Context, task *core.Task, root, shared string, owned []string, budget *deliveryHintBudget) *leaderReadHint {
	s, _ := ctx.Value(dispatchReadKey{}).(*dispatchSnapshot)
	if s == nil || task.ParentID == "" || task.ParentID != s.parent || task.ProjectID != s.project || task.Kind != "" || filepath.Clean(root) != s.root {
		return nil
	}
	brief := strings.Join([]string{task.Title, task.Description, strings.Join(owned, "\n"), shared}, "\n")
	files := s.reads.cited(brief)
	if reads := budget.pack(files); reads != nil {
		return &leaderReadHint{reads, "If needed, use these coordinator locations with read_batch instead of searching again. Verify current text and versions; lines may move."}
	}
	return nil
}

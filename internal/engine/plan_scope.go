package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

const (
	maxOwnedPathsPerTask  = 32
	maxOwnedPathBytes     = 256
	maxBatchSharedContext = 6144
)

// siblingScope gives a delegated worker compact visibility into its parallel
// siblings under the same coordinator parent (what each teammate owns), placed
// after task_id so it never invalidates the shared prompt-cache prefix.
type siblingScope struct {
	TaskID     string          `json:"task_id"`
	EmployeeID string          `json:"employee_id"`
	Title      string          `json:"title"`
	Status     core.TaskStatus `json:"status"`
	ReadOnly   bool            `json:"read_only,omitempty"`
	OwnedPaths []string        `json:"owned_paths,omitempty"`
}

func normalizeOwnedPaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > maxOwnedPathsPerTask {
		return nil, fmt.Errorf("at most %d owned_paths per task", maxOwnedPathsPerTask)
	}
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		if len(raw) > maxOwnedPathBytes {
			return nil, fmt.Errorf("owned_paths entry exceeds %d bytes", maxOwnedPathBytes)
		}
		p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if p == "" {
			return nil, errors.New("owned_paths entries must be non-empty relative paths")
		}
		if strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
			return nil, fmt.Errorf("owned_paths %q must be relative to the project root", raw)
		}
		clean := filepath.ToSlash(filepath.Clean(p))
		clean = strings.TrimPrefix(clean, "./")
		clean = strings.TrimSuffix(clean, "/")
		if clean == "" || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("owned_paths %q escapes the project root", raw)
		}
		low := strings.ToLower(clean)
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, clean)
	}
	return out, nil
}

func ownedPathsOverlap(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la == "." || lb == "." || la == lb {
		return true
	}
	return strings.HasPrefix(la, lb+"/") || strings.HasPrefix(lb, la+"/")
}

// validateConcurrentOwnedPaths rejects plans where two tasks that can execute
// concurrently (neither transitively depends on the other via depends_on)
// declare overlapping write scopes.
func validateConcurrentOwnedPaths(ordered []PlannedWork) error {
	reaches := make(map[string]map[string]bool, len(ordered))
	for _, task := range ordered {
		ancestors := map[string]bool{}
		for _, dep := range task.DependsOn {
			ancestors[dep] = true
			for grand := range reaches[dep] {
				ancestors[grand] = true
			}
		}
		reaches[task.Key] = ancestors
	}
	for i := 0; i < len(ordered); i++ {
		a := ordered[i]
		if a.ReadOnly || len(a.OwnedPaths) == 0 {
			continue
		}
		for j := i + 1; j < len(ordered); j++ {
			b := ordered[j]
			if b.ReadOnly || len(b.OwnedPaths) == 0 {
				continue
			}
			if reaches[a.Key][b.Key] || reaches[b.Key][a.Key] {
				continue // serialized by depends_on
			}
			for _, pa := range a.OwnedPaths {
				for _, pb := range b.OwnedPaths {
					if ownedPathsOverlap(pa, pb) {
						return fmt.Errorf("concurrent tasks %q and %q have overlapping owned_paths (%q vs %q); assign disjoint write scopes or add depends_on", a.Key, b.Key, pa, pb)
					}
				}
			}
		}
	}
	return nil
}

// TaskOwnedPaths returns the normalized write paths declared for a delegated
// task in its coordinator plan receipt, if any.
func (e *Engine) TaskOwnedPaths(ctx context.Context, task *core.Task) []string {
	if e == nil || e.store == nil || task == nil || task.ParentID == "" || task.ReadOnly {
		return nil
	}
	nodes, err := e.planNodes(ctx, task.ParentID)
	if err != nil {
		return nil
	}
	for _, node := range nodes {
		if node.TaskID == task.ID && len(node.OwnedPaths) > 0 {
			return append([]string(nil), node.OwnedPaths...)
		}
	}
	return nil
}

// taskPlanMeta returns the batch shared_context for task's own plan receipt
// and a map of taskID -> declared owned_paths for all nodes under task.ParentID.
func (e *Engine) taskPlanMeta(ctx context.Context, task *core.Task) (sharedContext string, ownedByTask map[string][]string, err error) {
	if e == nil || e.store == nil || task == nil || task.ParentID == "" {
		return "", nil, nil
	}
	plans, err := e.store.TaskPlans(ctx, task.ParentID)
	if err != nil {
		return "", nil, err
	}
	ownedByTask = map[string][]string{}
	for _, raw := range plans {
		var receipt PlanReceipt
		if json.Unmarshal([]byte(raw), &receipt) != nil {
			continue
		}
		inThisPlan := false
		for _, node := range receipt.Tasks {
			if len(node.OwnedPaths) > 0 {
				ownedByTask[node.TaskID] = node.OwnedPaths
			}
			if node.TaskID == task.ID {
				inThisPlan = true
			}
		}
		if inThisPlan && strings.TrimSpace(receipt.SharedContext) != "" {
			sharedContext = receipt.SharedContext
		}
	}
	return sharedContext, ownedByTask, nil
}

// siblingScopes returns compact metadata for sibling tasks under the same
// parent so a worker knows what teammates are modifying concurrently.
func (e *Engine) siblingScopes(ctx context.Context, task *core.Task, ownedByTask map[string][]string) ([]siblingScope, error) {
	if e == nil || e.store == nil || task == nil || task.ParentID == "" {
		return nil, nil
	}
	rows, err := e.store.ListActiveSiblingScopes(ctx, task.ParentID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	depSet := make(map[string]bool, len(task.DependencyTaskIDs))
	for _, id := range task.DependencyTaskIDs {
		depSet[id] = true
	}
	out := make([]siblingScope, 0, len(rows)-1)
	for _, row := range rows {
		if row.ID == task.ID || depSet[row.ID] {
			continue // self or already supplied in full via dependency_deliveries
		}
		if row.Status != core.TaskPending && row.Status != core.TaskRunning {
			continue // only active/queued parallel siblings matter for coordination
		}
		out = append(out, siblingScope{
			TaskID:     row.ID,
			EmployeeID: row.AssignedEmployeeID,
			Title:      store.BoundText(row.Title, 160),
			Status:     row.Status,
			ReadOnly:   row.ReadOnly,
			OwnedPaths: ownedByTask[row.ID],
		})
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

// isEarlierCompletedConversationDeliverable reports whether depID names a
// completed deliverable from a strictly earlier, already-completed coordinator
// turn in the exact same project and conversation (e.g., Turn 1 Architect/UX
// handoffs referenced by Turn 2 implementation tasks). Unfinished/concurrent
// roots or other conversations are always rejected.
func (e *Engine) isEarlierCompletedConversationDeliverable(ctx context.Context, currentParent *core.Task, depID string) (bool, error) {
	if e == nil || e.store == nil || currentParent == nil || currentParent.ConversationID == "" || depID == "" || depID == currentParent.ID {
		return false, nil
	}
	dep, err := e.store.GetTask(ctx, depID)
	if err != nil || dep == nil {
		return false, err
	}
	if dep.ProjectID != currentParent.ProjectID || dep.ConversationID != currentParent.ConversationID || dep.Status != core.TaskCompleted {
		return false, nil
	}
	if dep.ParentID == currentParent.ID {
		return true, nil
	}
	// Root task from an earlier completed turn in the same conversation.
	if dep.ParentID == "" {
		return dep.CreatedAt.Before(currentParent.CreatedAt), nil
	}
	depParent, err := e.store.GetTask(ctx, dep.ParentID)
	if err != nil || depParent == nil {
		return false, err
	}
	return depParent.ProjectID == currentParent.ProjectID &&
		depParent.ConversationID == currentParent.ConversationID &&
		depParent.Status == core.TaskCompleted &&
		depParent.CreatedAt.Before(currentParent.CreatedAt), nil
}

// validTaskDependency checks whether dep may be consumed as a dependency of
// task (either a sibling under the same parent, or a completed deliverable from
// an earlier settled turn of the same conversation).
func (e *Engine) validTaskDependency(ctx context.Context, task, dep *core.Task) (bool, error) {
	if task == nil || dep == nil || task.ParentID == "" || dep.ProjectID != task.ProjectID {
		return false, nil
	}
	if dep.ParentID == task.ParentID {
		return true, nil
	}
	if dep.Status != core.TaskCompleted || task.ConversationID == "" || dep.ConversationID != task.ConversationID {
		return false, nil
	}
	parent, err := e.store.GetTask(ctx, task.ParentID)
	if err != nil || parent == nil {
		return false, err
	}
	return e.isEarlierCompletedConversationDeliverable(ctx, parent, dep.ID)
}

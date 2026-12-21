package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"log"
)

// Recovery observes only. A process killed between checkout and include copy
// leaves no proof of completion, so a matching Git HEAD alone cannot admit it.
func (e *Engine) reconcileExecutions(ctx context.Context) error {
	bindings, err := e.store.LiveExecutionBindings(ctx)
	if err != nil {
		return err
	}
	ops, err := e.store.PendingExecutionOperations(ctx)
	if err != nil {
		return err
	}
	pending := map[string]store.ExecutionOperation{}
	for _, op := range ops {
		pending[op.BindingID] = op
	}
	known := map[string]bool{}
	for _, b := range bindings {
		known[b.ProjectID+"/"+b.Scope] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.reconcileExecution(ctx, b, pending[b.ID]); err != nil {
			log.Printf("workspace %s: reconciliation required: %v", b.ID, err)
		}
	}
	inventory, err := e.opts.Worktrees.Inventory()
	if err != nil {
		return err
	}
	for project, names := range inventory {
		registered, err := e.store.ManagedScopes(ctx, project)
		if err != nil {
			return err
		}
		for _, scope := range names {
			if !known[project+"/"+scope] && registered[scope] == "" {
				log.Printf("unregistered worktree retained: %s/%s", project, scope)
			}
		}
	}
	return nil
}
func (e *Engine) reconcileExecution(ctx context.Context, b core.ExecutionBinding, op store.ExecutionOperation) error {
	if op.ID != "" && (op.State != "needs_reconciliation" || b.State != core.BindingQuarantined) {
		return e.store.QuarantineWorkspaceOperation(ctx, b, op)
	}
	if b.State == core.BindingQuarantined {
		return nil
	}
	reason := "operation_status_unknown"
	if op.ID == "" {
		switch b.State {
		case core.BindingRemoving:
			if e.opts.Worktrees.ConfirmAbsent(ctx, b.ProjectID, b.RepositoryRoot, b.Scope, b.RepositoryIdentity, b.CanonicalRoot) == nil {
				return e.store.TransitionExecutionBinding(ctx, b, core.BindingRemoved, "")
			}
		case core.BindingReady, core.BindingRetained:
			if _, err := e.verifyBinding(ctx, b); err == nil {
				return nil
			}
			reason = "workspace_binding_changed"
		case core.BindingLeased:
			reason = "process_cleanup_unknown"
		case core.BindingPreparing:
			reason = "checkout_unconfirmed"
		}
	}
	return e.store.TransitionExecutionBinding(ctx, b, core.BindingQuarantined, reason)
}

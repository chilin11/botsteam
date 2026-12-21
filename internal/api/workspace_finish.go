package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

type finishManifest struct {
	Plan      worktree.FinishPlan
	Selection int64
	Protected bool
}

func (s *Server) previewFinish(ctx context.Context, w http.ResponseWriter, v workspaceState, x workspaceRequest) {
	if x.Action == "discard" && v.protected {
		workspaceError(w, "recovery_points_protected", nil)
		return
	}
	b := v.binding
	p, err := s.worktreeManager().PlanFinish(ctx, b, x.Action, x.Branch, 0)
	if err != nil {
		if errors.Is(err, worktree.ErrConflict) {
			workspaceError(w, "merge_conflict", map[string]any{"conflicts": p.Conflicts})
		} else {
			workspaceError(w, workspaceCode(err), nil)
		}
		return
	}
	manifest := jsonString(finishManifest{p, *x.Revision, v.protected})
	expires := time.Now().UTC().Add(5 * time.Minute)
	op, fresh, err := s.store.BeginExecutionOperation(ctx, b, store.ExecutionOperation{ID: core.NewID("wop"), Action: x.Action, State: "preview", ExpiresAt: expires.UnixMilli(), ManifestJSON: manifest, RequestDigest: fileVersion([]byte(manifest))})
	if err != nil || !fresh {
		workspaceError(w, "preview_stale", nil)
		return
	}
	writeJSON(w, 200, map[string]any{"preview_id": op.ID, "expires_at": expires, "action": x.Action, "branch_name": x.Branch, "allowed": true, "base_commit": p.Base, "workspace_head": p.Head, "workspace_tree": p.Tree, "target_branch": p.TargetBranch, "target_head": p.TargetHead, "candidate_commit": p.Candidate, "changed_files": p.Changed, "unmerged_files": p.Unmerged, "ignored_files": p.Ignored, "ignored_paths": p.IgnoredPaths, "untracked_files": p.Untracked, "untracked_paths": p.UntrackedPaths, "excluded_files": len(p.ExcludedPaths), "excluded_paths": p.ExcludedPaths, "conflicts": p.Conflicts, "manifest_digest": op.RequestDigest, "requires_second_confirmation": x.Action == "discard", "cleanup_allowed": !v.protected && (x.Action == "discard" || p.Ignored == 0 && len(p.ExcludedPaths) == 0), "recovery_protected": v.protected})
}
func (s *Server) finishWorkspace(ctx context.Context, w http.ResponseWriter, v workspaceState, x workspaceRequest, digest string) {
	if !x.Confirm {
		workspaceError(w, "user_confirmation_required", nil)
		return
	}
	b := v.binding
	op, err := s.store.ExecutionOperation(ctx, x.PreviewID, false)
	var frozen finishManifest
	if err != nil || op.BindingID != b.ID || op.Generation != b.Generation || op.Action != x.Action || op.State != "preview" || op.ExpiresAt <= time.Now().UnixMilli() || op.ExpectedRevision != b.Revision || json.Unmarshal([]byte(op.ManifestJSON), &frozen) != nil || frozen.Selection != *x.Revision || frozen.Plan.WorkspaceRev != b.WorkspaceRev || frozen.Plan.Branch != x.Branch || frozen.Plan.Action != x.Action || frozen.Protected != v.protected {
		workspaceError(w, "preview_stale", nil)
		return
	}
	p := frozen.Plan
	if x.Action == "discard" {
		if v.protected {
			workspaceError(w, "recovery_points_protected", nil)
			return
		}
		if x.Unmerged == nil || *x.Unmerged != p.Unmerged || x.Ignored == nil || *x.Ignored != p.Ignored || p.Untracked > 0 && x.Untracked == nil || x.Untracked != nil && *x.Untracked != p.Untracked || len(p.ExcludedPaths) > 0 && x.Excluded == nil || x.Excluded != nil && *x.Excluded != len(p.ExcludedPaths) {
			workspaceError(w, "discard_confirmation_mismatch", nil)
			return
		}
	}
	m := s.worktreeManager()
	if err = m.ValidateFinish(ctx, b, p); err != nil {
		workspaceError(w, workspaceCode(err), nil)
		return
	}
	work, stop := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Second)
	defer stop()
	ctx = work
	lease, op, err := s.store.StartWorkspaceOperation(ctx, b, op, core.NewID("finish"), x.RequestID, digest, *x.Revision)
	if err != nil {
		if errors.Is(err, store.ErrExecutionBusy) {
			workspaceError(w, "repository_operation_busy", nil)
		} else {
			workspaceError(w, "preview_stale", nil)
		}
		return
	}
	if err = m.ValidateFinish(ctx, b, p); err != nil {
		code := workspaceCode(err)
		if settleErr := s.store.RejectPreparedWorkspace(ctx, lease, op, p.Head, code); settleErr != nil {
			s.unknownWorkspace(w, ctx, lease, op)
			return
		}
		workspaceError(w, code, op.ID)
		return
	}
	if err = s.store.AdvanceExecutionOperation(ctx, lease, op, "applying", "", ""); err != nil {
		s.unknownWorkspace(w, ctx, lease, op)
		return
	}
	op.State = "applying"
	if err = m.Publish(ctx, b, p, op.ID); err != nil {
		s.unknownWorkspace(w, ctx, lease, op)
		return
	}
	removed := false
	reason := ""
	cleanup := "retained"
	outcome := "committed"
	protected, protectErr := s.store.ManagedRootProtected(ctx, b.ProjectID, b.Scope)
	switch {
	case protected || protectErr != nil:
		reason = "recovery_points_protected"
		cleanup = "retained_protected"
	case p.Action != "discard" && len(p.ExcludedPaths) > 0:
		reason = "staged_content_retained"
		cleanup = "retained_staged"
	case p.Action != "discard" && p.Ignored != 0:
		reason = "ignored_files_present"
		cleanup = "retained_ignored"
	default:
		if err = s.store.BeginWorkspaceRemoval(ctx, lease, op.ID); err == nil {
			lease.State = core.BindingRemoving
			lease.Revision++
			err = m.RemoveConfirmed(ctx, b, p)
			if err == nil {
				removed = true
				cleanup = "removed"
			} else if _, verifyErr := s.verifyWorkspace(ctx, v); verifyErr != nil {
				s.unknownWorkspace(w, ctx, lease, op)
				return
			}
		}
		if err != nil {
			reason = "cleanup_failed"
			cleanup = "retained_cleanup_failed"
		}
	}
	if !removed && p.Action == "discard" {
		outcome = "rejected"
	}
	receipt := finishResult(op, p, outcome, cleanup, reason, removed)
	if err = s.store.SettleWorkspaceFinish(ctx, lease, op, p.Head, outcome, jsonString(receipt), reason, removed); err != nil {
		s.unknownWorkspace(w, ctx, lease, op)
		return
	}
	if outcome == "rejected" {
		workspaceError(w, reason, op.ID)
		return
	}
	writeJSON(w, 200, receipt)
}
func finishResult(op store.ExecutionOperation, p worktree.FinishPlan, state, cleanup, reason string, removed bool) map[string]any {
	status := core.BindingRetained
	if removed {
		status = core.BindingRemoved
	}
	out := map[string]any{"operation_id": op.ID, "state": state, "action": op.Action, "workspace_state": status, "cleanup_state": cleanup, "needs_reverify": op.Action == "merge" && state == "committed"}
	if p.Result != "" {
		out["result_commit"] = p.Result
	}
	if p.Branch != "" {
		out["branch_name"] = p.Branch
	}
	if reason != "" {
		out["reason"] = reason
	}
	return out
}
func (s *Server) workspaceReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.restoreAuth(w, r) {
		return
	}
	var project string
	var confirm, verified bool
	if !decodeNotificationObject(w, r, map[string]any{"project_id": &project, "confirm": &confirm, "verified_externally": &verified}) || !confirm || project == "" {
		workspaceError(w, "user_confirmation_required", nil)
		return
	}
	admitted, ok := s.publications.Begin()
	if !ok {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	defer admitted()
	ctx := r.Context()
	op, err := s.store.ExecutionOperation(ctx, r.PathValue("id"), false)
	if err != nil || op.ProjectID != project || op.ConversationID == "" {
		workspaceError(w, "operation_not_found", nil)
		return
	}
	if op.State != "needs_reconciliation" {
		writeJSON(w, 200, operationDTO(op))
		return
	}
	v, code := s.workspaceState(ctx, project, op.ConversationID)
	if code != "" || v.binding.ID != op.BindingID || v.conversation.LoopID != "" || v.binding.State != core.BindingQuarantined {
		workspaceError(w, "workspace_binding_changed", nil)
		return
	}
	leave, ok := s.workspaceClaim(v, "reconcile", op.Action)
	if !ok {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	defer leave()
	admitted()
	release, err := s.engine.AcquireWorkspaceFence(ctx, project, op.ConversationID)
	if err != nil {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	defer release()
	b := v.binding
	if v.idleReason != "workspace_quarantined" {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	if op.Action == "create" || op.Action == "setup" || op.ErrorCode == "not_started" {
		s.reconcileInitialization(ctx, w, v, op, verified)
		return
	}
	var frozen finishManifest
	if json.Unmarshal([]byte(op.ManifestJSON), &frozen) != nil || frozen.Plan.Action != op.Action || frozen.Selection != v.selection.Ref.SelectionRevision {
		workspaceError(w, "reconciliation_required", op.ID)
		return
	}
	p := frozen.Plan
	m := s.worktreeManager()
	removed := m.ConfirmAbsent(ctx, project, b.RepositoryRoot, b.Scope, b.RepositoryIdentity, b.CanonicalRoot) == nil
	if !removed {
		if _, err = s.verifyWorkspace(ctx, v); err != nil {
			workspaceError(w, "workspace_binding_changed", nil)
			return
		}
	}
	if worktree.VerifyFinishPin(ctx, b, p, op.ID) != nil || op.Action == "discard" && !removed || op.Action != "discard" && worktree.VerifyDelivery(ctx, b, p) != nil {
		if !removed && m.FinishUnpublished(ctx, b, p) {
			s.recordWorkspaceObservation(ctx, w, v, op, b.WorktreeIdentity, p.Head, "not_applied", false, false)
			return
		}
		if verified && !removed {
			info, err := s.verifyWorkspace(ctx, v)
			if err == nil {
				s.recordWorkspaceObservation(ctx, w, v, op, b.WorktreeIdentity, info.HeadSHA, "externally_verified", false, false)
				return
			}
		}
		manualWorkspaceCheck(w, op, "verify_delivery_and_cleanup")
		return
	}
	cleanup := "retained"
	if removed {
		cleanup = "removed"
	}
	receipt := finishResult(op, p, "committed", cleanup, "", removed)
	if err = s.store.SettleWorkspaceFinish(ctx, b, op, p.Head, "committed", jsonString(receipt), "", removed); err != nil {
		workspaceError(w, "operation_status_unknown", op.ID)
		return
	}
	writeJSON(w, 200, receipt)
}

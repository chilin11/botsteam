package api

import (
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
)

func manualWorkspaceCheck(w http.ResponseWriter, op store.ExecutionOperation, reason string) {
	writeJSON(w, 409, map[string]any{"code": "reconciliation_required", "error": "reconciliation_required", "reason": reason, "operation_id": op.ID, "state": "needs_reconciliation", "action": op.Action, "manual_verification_required": true})
}
func (s *Server) recordWorkspaceObservation(ctx context.Context, w http.ResponseWriter, v workspaceState, op store.ExecutionOperation, identity, head, reason string, committed, absent bool) {
	if err := s.store.RecoverWorkspace(ctx, v.binding, op, identity, head, reason, committed, absent); err != nil {
		workspaceError(w, "operation_status_unknown", op.ID)
		return
	}
	current, err := s.store.ExecutionOperation(ctx, op.ID, false)
	if err != nil {
		workspaceError(w, "operation_status_unknown", op.ID)
		return
	}
	writeJSON(w, 200, operationDTO(current))
}
func (s *Server) reconcileInitialization(ctx context.Context, w http.ResponseWriter, v workspaceState, op store.ExecutionOperation, verified bool) {
	b := v.binding
	m := s.worktreeManager()
	if op.Action == "create" {
		repo, err := filepath.EvalSymlinks(v.project.RootPath)
		if err != nil || repo != b.RepositoryRoot {
			workspaceError(w, "workspace_binding_changed", nil)
			return
		}
		if m.ConfirmAbsent(ctx, b.ProjectID, repo, b.Scope, b.RepositoryIdentity, b.CanonicalRoot) == nil {
			s.recordWorkspaceObservation(ctx, w, v, op, b.WorktreeIdentity, b.ObservedHead, "checkout_absent", false, true)
			return
		}
		var evidence struct {
			Base      string `json:"base_commit"`
			Identity  string `json:"identity"`
			Digest    string `json:"checkout_digest"`
			Selection int64  `json:"selection_revision"`
		}
		if json.Unmarshal([]byte(op.ManifestJSON), &evidence) != nil || evidence.Base != b.BaseCommit || evidence.Selection != v.selection.Ref.SelectionRevision {
			manualWorkspaceCheck(w, op, "verify_creation_intent")
			return
		}
		info, err := m.Verify(ctx, b.ProjectID, repo, b.Scope)
		if err != nil || info.RepositoryIdentity != b.RepositoryIdentity || info.CommonDir != b.CommonDir || info.CanonicalRoot != b.CanonicalRoot || info.HeadSHA != b.BaseCommit {
			manualWorkspaceCheck(w, op, "verify_checkout_or_remove_externally")
			return
		}
		if b.WorktreeIdentity != "" {
			if _, err = s.verifyWorkspace(ctx, v); err != nil {
				workspaceError(w, "workspace_binding_changed", nil)
				return
			}
		}
		if evidence.Digest != "" {
			digest, err := worktree.CreationWitness(ctx, b.CanonicalRoot)
			if err != nil || digest != evidence.Digest || evidence.Identity != info.WorktreeIdentity {
				manualWorkspaceCheck(w, op, "verify_checkout_or_remove_externally")
				return
			}
		} else if b.WorktreeIdentity == "" {
			manualWorkspaceCheck(w, op, "verify_checkout_or_remove_externally")
			return
		}
		s.recordWorkspaceObservation(ctx, w, v, op, info.WorktreeIdentity, info.HeadSHA, "", true, false)
		return
	}
	info, err := s.verifyWorkspace(ctx, v)
	if err != nil {
		workspaceError(w, "workspace_binding_changed", nil)
		return
	}
	reason := "not_started"
	if op.ErrorCode != "not_started" {
		if !verified {
			manualWorkspaceCheck(w, op, "verify_setup_process_stopped_and_files")
			return
		}
		reason = "externally_verified"
	}
	s.recordWorkspaceObservation(ctx, w, v, op, info.WorktreeIdentity, info.HeadSHA, reason, false, false)
}

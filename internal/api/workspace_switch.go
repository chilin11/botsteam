package api

import (
	"botsteam/internal/core"
	"botsteam/internal/process"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

func (s *Server) switchWorkspace(ctx context.Context, w http.ResponseWriter, v workspaceState, x workspaceRequest, digest string) {
	b := v.binding
	ref := core.ExecutionRef{SelectionRevision: *x.Revision}
	m := s.worktreeManager()
	if x.Mode == "managed_worktree" && v.unsupported != "" {
		if x.Strategy == "create" && v.unsupported == "managed_broker_unavailable" {
			if err := worktree.CheckBaseline(ctx, v.project.RootPath); err != nil {
				workspaceError(w, workspaceCode(err), nil)
				return
			}
		}
		workspaceError(w, v.unsupported, nil)
		return
	}
	op := store.ExecutionOperation{ID: core.NewID("wop"), RequestID: x.RequestID, RequestDigest: digest, Action: "switch", State: "preparing", ManifestJSON: "{}"}
	status := 200
	result := map[string]any{"mode": x.Mode, "selection_revision": *x.Revision + 1}
	if x.Strategy == "create" {
		if b.ID != "" && b.State != core.BindingRemoved {
			workspaceError(w, "workspace_exists", nil)
			return
		}
		repo := v.project.RootPath
		if err := worktree.CheckBaseline(ctx, repo); err != nil {
			workspaceError(w, workspaceCode(err), nil)
			return
		}
		scope := core.NewID("bt")
		plan, err := m.PlanCreate(ctx, x.ProjectID, repo, scope)
		var warn *worktree.DiskWarning
		if errors.As(err, &warn) && plan != nil {
			confirmation := s.previewToken(fmt.Sprintf("disk-v1\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s\x00%d", x.ProjectID, v.conversation.ID, *x.Revision, plan.RepositoryIdentity, plan.BaseCommit, warn.Volume, warn.RequiredBytes))
			if !x.AllowLowDiskSpace || !equal(x.DiskConfirmation, confirmation) {
				writeJSON(w, 507, map[string]any{"error": warn.Code, "reason": warn.Code, "code": warn.Code, "details": warn, "disk_confirmation": confirmation})
				return
			}
			result["disk_override"] = warn
		} else if err != nil {
			workspaceError(w, workspaceCode(err), nil)
			return
		}
		rev, err := s.store.ProjectBindingRevision(ctx, x.ProjectID)
		if err != nil {
			workspaceError(w, "workspace_storage_unavailable", nil)
			return
		}
		b = core.ExecutionBinding{ID: core.NewID("wb"), Generation: b.Generation + 1, Kind: core.BindingManaged, Scope: scope, ProjectID: x.ProjectID, ConversationID: v.conversation.ID, ProjectBindingRevision: rev, RepositoryRoot: plan.RepositoryRoot, RepositoryIdentity: plan.RepositoryIdentity, CanonicalRoot: plan.CanonicalRoot, CommonDir: plan.CommonDir, BaseCommit: plan.BaseCommit, BaseTree: plan.BaseTree, BaseBranch: plan.BaseBranch}
		op.Action = "create"
		op.ManifestJSON = jsonString(map[string]any{"base_commit": b.BaseCommit, "selection_revision": *x.Revision, "disk_override": warn})
		b, op, err = s.store.ReserveWorkspaceCreation(ctx, b, op, *x.Revision)
		if err != nil {
			if errors.Is(err, store.ErrExecutionBusy) {
				workspaceError(w, "repository_operation_busy", nil)
			} else {
				workspaceError(w, workspaceCode(err), nil)
			}
			return
		}
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		ctx = work
		info, err := m.EnsureWithOptions(ctx, b.ProjectID, b.RepositoryRoot, b.Scope, worktree.Options{CreateOnly: true, BaseCommit: b.BaseCommit, RepositoryIdentity: b.RepositoryIdentity, AllowLowDiskSpace: warn != nil && x.AllowLowDiskSpace})
		if err == nil {
			var witness string
			witness, err = worktree.CreationWitness(ctx, info.CanonicalRoot)
			if err == nil {
				manifest := jsonString(map[string]any{"base_commit": b.BaseCommit, "selection_revision": *x.Revision, "disk_override": warn, "identity": info.WorktreeIdentity, "checkout_digest": witness, "copied_includes": info.CopiedIncludes, "skipped_includes": info.SkippedIncludes})
				err = s.store.WitnessCreation(ctx, b, op, manifest)
			}
		}
		if err == nil {
			err = s.store.ReadyExecutionBinding(ctx, b, info.WorktreeIdentity, info.HeadSHA)
		}
		if err != nil {
			s.unknownWorkspace(w, ctx, b, op)
			return
		}
		b.State = core.BindingReady
		b.WorktreeIdentity = info.WorktreeIdentity
		b.ObservedHead = info.HeadSHA
		b.Revision++
		result["copied_includes"] = info.CopiedIncludes
		result["skipped_includes"] = info.SkippedIncludes
		status = 201
	} else {
		if b.ID == "" || b.ID != x.BindingID || b.Generation != x.Generation || x.Mode == v.selection.Mode || b.State == core.BindingRemoved && x.Mode != "shared" {
			workspaceError(w, "workspace_binding_changed", nil)
			return
		}
		if b.State != core.BindingRemoved {
			if _, err := s.verifyWorkspace(ctx, v); err != nil {
				workspaceError(w, "workspace_binding_changed", nil)
				return
			}
		}
	}
	if x.Mode == "managed_worktree" {
		ref.BindingID = b.ID
		ref.Generation = b.Generation
		ref.ProjectBindingRevision = b.ProjectBindingRevision
	}
	if err := s.store.CommitWorkspaceSelection(ctx, b, ref, op, jsonString(result)); err != nil {
		if op.Action == "create" {
			s.unknownWorkspace(w, ctx, b, op)
		} else {
			workspaceError(w, workspaceCode(err), nil)
		}
		return
	}
	current, code := s.workspaceState(ctx, b.ProjectID, b.ConversationID)
	if code != "" {
		workspaceError(w, "operation_status_unknown", op.ID)
		return
	}
	dto := s.workspaceDTO(ctx, current)
	for k, value := range result {
		dto[k] = value
	}
	dto["operation_id"] = op.ID
	dto["state"] = "committed"
	writeJSON(w, status, dto)
}
func (s *Server) unknownWorkspace(w http.ResponseWriter, ctx context.Context, b core.ExecutionBinding, op store.ExecutionOperation) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.store.QuarantineWorkspaceOperation(cleanup, b, op); err == nil {
		workspaceError(w, "reconciliation_required", op.ID)
		return
	}
	workspaceError(w, "operation_status_unknown", op.ID)
}
func (s *Server) setupWorkspace(ctx context.Context, w http.ResponseWriter, v workspaceState, x workspaceRequest, digest string) {
	if v.unsupported != "" {
		workspaceError(w, v.unsupported, nil)
		return
	}
	b := v.binding
	m := s.worktreeManager()
	_, sha, approved := m.InspectScripts(b.ProjectID, b.RepositoryRoot)
	if !x.Confirm || !approved || sha != x.ScriptSHA {
		workspaceError(w, "script_approval_required", nil)
		return
	}
	intent := store.ExecutionOperation{ID: core.NewID("wop"), Action: "setup", ManifestJSON: jsonString(map[string]string{"script_sha": sha})}
	lease, op, err := s.store.StartWorkspaceOperation(ctx, b, intent, core.NewID("setup"), x.RequestID, digest, *x.Revision)
	if err != nil {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	if err = s.store.AdvanceExecutionOperation(ctx, lease, op, "applying", "", ""); err != nil {
		s.unknownWorkspace(w, ctx, lease, op)
		return
	}
	op.State = "applying"
	_, runErr := m.RunApprovedSetupSHA(ctx, b.ProjectID, b.RepositoryRoot, b.Scope, x.ScriptSHA)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	info, err := s.verifyWorkspace(cleanup, v)
	if errors.Is(runErr, process.ErrCleanupUnknown) || err != nil {
		s.unknownWorkspace(w, cleanup, lease, op)
		return
	}
	receipt := map[string]any{"operation_id": op.ID, "state": "committed", "action": "setup", "success": runErr == nil}
	if runErr != nil {
		receipt["reason"] = "setup_failed"
	}
	if err = s.store.SettleSetup(cleanup, lease, op, info.HeadSHA, jsonString(receipt)); err != nil {
		s.unknownWorkspace(w, cleanup, lease, op)
		return
	}
	writeJSON(w, 200, receipt)
}

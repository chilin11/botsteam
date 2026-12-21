package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

func (s *Server) workspaceRoutes() {
	s.mux.HandleFunc("GET /api/conversations/{id}/workspace", s.workspaceStatus)
	for _, action := range []string{"switch", "finish-preview", "finish", "setup"} {
		s.mux.HandleFunc("POST /api/conversations/{id}/workspace/"+action, func(w http.ResponseWriter, r *http.Request) { s.workspaceMutation(w, r, action) })
	}
	s.mux.HandleFunc("GET /api/workspace-operations/{id}", s.workspaceReceipt)
	s.mux.HandleFunc("GET /api/workspace-operations/by-request/{request}", s.workspaceReceipt)
	s.mux.HandleFunc("POST /api/workspace-operations/{id}/reconcile", s.workspaceReconcile)
}

type workspaceRequest struct {
	ProjectID, BindingID, RequestID, Strategy, Mode, Action, Branch, PreviewID, ScriptSHA, DiskConfirmation string
	Generation                                                                                              int64
	Revision                                                                                                *int64
	AllowLowDiskSpace, Confirm                                                                              bool
	Unmerged, Ignored, Untracked, Excluded                                                                  *int
}

func (x *workspaceRequest) parse(w http.ResponseWriter, r *http.Request, route string) bool {
	fields := map[string]any{"project_id": &x.ProjectID, "binding_id": &x.BindingID, "generation": &x.Generation, "expected_selection_revision": &x.Revision}
	if route != "finish-preview" {
		fields["request_id"] = &x.RequestID
	}
	switch route {
	case "switch":
		fields["strategy"] = &x.Strategy
		fields["mode"] = &x.Mode
		fields["allow_low_disk_space"] = &x.AllowLowDiskSpace
		fields["disk_confirmation"] = &x.DiskConfirmation
	case "setup":
		fields["script_sha"] = &x.ScriptSHA
		fields["confirm"] = &x.Confirm
	case "finish", "finish-preview":
		fields["action"] = &x.Action
		fields["branch_name"] = &x.Branch
		if route == "finish" {
			fields["preview_id"] = &x.PreviewID
			fields["confirm"] = &x.Confirm
			fields["confirm_unmerged_files"] = &x.Unmerged
			fields["confirm_ignored_files"] = &x.Ignored
			fields["confirm_untracked_files"] = &x.Untracked
			fields["confirm_excluded_files"] = &x.Excluded
		}
	}
	if !decodeNotificationObject(w, r, fields) || x.Revision == nil || *x.Revision < 0 || x.ProjectID == "" || route != "finish-preview" && (strings.TrimSpace(x.RequestID) == "" || len(x.RequestID) > 128 || strings.ContainsAny(x.RequestID, "\x00\r\n/")) {
		return false
	}
	switch route {
	case "switch":
		return x.Mode == "shared" && x.Strategy == "" && !x.AllowLowDiskSpace || x.Mode == "managed_worktree" && (x.Strategy == "create" && x.BindingID == "" && x.Generation == 0 || x.Strategy == "resume" && !x.AllowLowDiskSpace)
	case "setup":
		return x.ScriptSHA != ""
	default:
		return (x.Action == "merge" || x.Action == "discard" || x.Action == "branch") && (x.Branch == "" || x.Action == "branch") && (route == "finish-preview" || x.PreviewID != "")
	}
}
func jsonString(v any) string { raw, _ := json.Marshal(v); return string(raw) }
func workspaceCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, worktree.ErrNotGit) {
		return "not_git_repository"
	}
	switch err.Error() {
	case "invalid_request", "unsupported_workspace", "workspace_inaccessible", "workspace_exists", "workspace_removed", "workspace_binding_changed", "workspace_quarantined", "stale_selection", "stale_lease", "preview_stale", "request_id_reused", "repository_root_required", "missing_base_commit", "unsupported_git_state", "unsafe_content_conversion", "main_workspace_dirty", "target_branch_changed", "target_head_changed", "merge_conflict", "invalid_branch_name", "branch_exists", "recovery_points_protected", "workspace_busy", "active_command_jobs", "conversation_busy", "preview_service_running", "restore_in_progress", "managed_broker_unavailable", "acp_isolation_unsupported", "remote_isolation_unsupported", "unattended_operation_forbidden", "script_approval_required", "disk_space_unknown", "insufficient_disk_space":
		return err.Error()
	}
	return "workspace_storage_unavailable"
}
func workspaceError(w http.ResponseWriter, code string, details any) {
	status := 409
	switch code {
	case "invalid_request", "invalid_branch_name":
		status = 400
	case "conversation_not_found", "operation_not_found", "workspace_not_found":
		status = 404
	case "user_confirmation_required", "unattended_operation_forbidden", "script_approval_required":
		status = 403
	case "workspace_busy", "active_command_jobs", "conversation_busy", "preview_service_running", "restore_in_progress", "repository_operation_busy":
		status = 423
	case "insufficient_disk_space", "disk_space_unknown":
		status = 507
	case "workspace_storage_unavailable", "reconciliation_required", "operation_status_unknown":
		status = 503
	}
	out := map[string]any{"error": code, "code": code, "reason": code}
	if details != nil {
		if data, ok := details.(map[string]any); ok && code == "merge_conflict" {
			out["conflicts"] = data["conflicts"]
		}
		out["details"] = details
		if id, ok := details.(string); ok {
			out["operation_id"] = id
		}
	}
	writeJSON(w, status, out)
}

type workspaceState struct {
	operation               string
	project                 *core.Project
	conversation            *core.Conversation
	selection               store.ExecutionSelection
	binding                 core.ExecutionBinding
	protected               bool
	idleReason, unsupported string
}

func (s *Server) workspaceState(ctx context.Context, project, id string) (workspaceState, string) {
	var v workspaceState
	var err error
	if s.engine == nil || project == "" {
		return v, "invalid_request"
	}
	v.conversation, err = s.store.GetConversation(ctx, id)
	if err != nil || v.conversation == nil || v.conversation.ProjectID != project {
		return v, "conversation_not_found"
	}
	v.project, err = s.store.GetProject(ctx, project)
	if err != nil || v.project == nil {
		return v, "conversation_not_found"
	}
	v.selection, err = s.store.ConversationExecution(ctx, project, id)
	if err != nil {
		return v, "workspace_storage_unavailable"
	}
	v.binding, err = s.store.LatestExecution(ctx, project, id)
	if err != nil {
		return v, "workspace_storage_unavailable"
	}
	b := v.binding
	if v.selection.Ref.BindingID != "" && (v.selection.Ref.BindingID != b.ID || v.selection.Ref.Generation != b.Generation) {
		return v, "workspace_binding_changed"
	}
	if b.ID != "" {
		v.protected, err = s.store.ManagedRootProtected(ctx, project, b.Scope)
		if err != nil {
			return v, "workspace_storage_unavailable"
		}
	}
	switch {
	case v.conversation.LoopID != "":
		v.unsupported = "unattended_operation_forbidden"
	case remoteProject(v.project):
		v.unsupported = "remote_isolation_unsupported"
	case v.conversation.Archived || core.IsDirectorylessProject(v.project) || !filepath.IsAbs(v.project.RootPath):
		v.unsupported = "unsupported_workspace"
	default:
		bot := v.project.DefaultEmployeeID
		if v.project.Mode == core.ModeLeader {
			bot = v.project.LeaderEmployeeID
		}
		bot, err = s.store.WorkspaceEmployee(ctx, project, id, bot)
		if err != nil {
			return v, "workspace_storage_unavailable"
		}
		employee, err := s.store.GetEmployee(ctx, bot)
		if err != nil {
			return v, "workspace_storage_unavailable"
		}
		if employee == nil {
			v.unsupported = "unsupported_workspace"
			break
		}
		provider := employee.ProviderID
		if override, ok := v.conversation.ModelOverrides[bot]; ok {
			provider = override.ProviderID
		}
		if core.IsACPProvider(provider) || core.IsACPProvider(employee.FallbackProviderID) {
			v.unsupported = "acp_isolation_unsupported"
		} else if !s.engine.ManagedExecutionAvailable() {
			v.unsupported = "managed_broker_unavailable"
		}
	}
	if b.ID != "" {
		v.operation, err = s.store.WorkspacePending(ctx, b.ID)
		if err != nil {
			return v, "workspace_storage_unavailable"
		}
	}
	if err = s.store.WorkspaceBusy(ctx, project, id); err != nil {
		v.idleReason = workspaceCode(err)
	} else if b.ID != "" && ManagedPreviewActive(b.ID, b.Generation) || localPreviews.Status("local:"+project).Running {
		v.idleReason = "preview_service_running"
	} else if b.State == core.BindingQuarantined {
		v.idleReason = "workspace_quarantined"
	} else if v.operation != "" {
		v.idleReason = "workspace_busy"
	} else if b.ID != "" && b.State != core.BindingReady && b.State != core.BindingRetained && b.State != core.BindingRemoved {
		v.idleReason = "workspace_busy"
	}
	return v, ""
}
func (s *Server) workspaceDTO(ctx context.Context, v workspaceState) map[string]any {
	b, x := v.binding, v.selection
	live := b.ID != "" && b.State != core.BindingRemoved
	out := map[string]any{"project_id": v.project.ID, "conversation_id": v.conversation.ID, "mode": x.Mode, "selection_revision": x.Ref.SelectionRevision, "idle": v.idleReason == "", "idle_reason": v.idleReason}
	if v.operation != "" {
		out["operation_id"] = v.operation
	}
	reason := v.unsupported
	if !live && (reason == "" || reason == "managed_broker_unavailable") {
		if err := worktree.CheckBaseline(ctx, v.project.RootPath); err != nil {
			reason = workspaceCode(err)
		}
	}
	if b.ID != "" {
		data := map[string]any{"id": b.ID, "generation": b.Generation, "state": b.State, "workspace_revision": b.WorkspaceRev, "base_commit": b.BaseCommit, "base_branch": b.BaseBranch, "head_commit": b.ObservedHead, "recovery_protected": v.protected, "changed_files": nil, "unmerged_files": nil, "ignored_files": nil, "untracked_files": nil}
		if live && v.idleReason == "" {
			info, err := s.verifyWorkspace(ctx, v)
			if err != nil {
				v.idleReason = "workspace_binding_changed"
				out["idle"] = false
				out["idle_reason"] = v.idleReason
			} else {
				data["head_commit"] = info.HeadSHA
				if plan, err := worktree.WorkspaceCounts(ctx, b); err == nil {
					data["changed_files"] = plan.Changed
					data["unmerged_files"] = plan.Unmerged
					data["ignored_files"] = plan.Ignored
					data["untracked_files"] = plan.Untracked
				} else {
					data["count_reason"] = workspaceCode(err)
				}
				spec, sha, approved := s.worktreeManager().InspectScripts(b.ProjectID, b.RepositoryRoot)
				if spec.Setup != "" {
					data["script_setup"] = spec.Setup
					data["script_sha"] = sha
					data["script_approved"] = approved
				}
			}
		}
		out["binding"] = data
	}
	out["supported"] = reason == ""
	out["reason"] = reason
	actions := map[string]restoreChoice{}
	for _, a := range []string{"create", "resume", "switch_shared", "merge", "branch", "discard", "setup"} {
		why := v.idleReason
		if why == "" {
			switch {
			case v.conversation.LoopID != "" || remoteProject(v.project) || v.conversation.Archived:
				why = reason
			case a == "switch_shared":
				if x.Mode == "shared" {
					why = "already_shared"
				}
			case a == "create":
				why = reason
				if live {
					why = "workspace_exists"
				}
			case !live:
				why = "workspace_not_found"
			case a == "resume":
				why = reason
				if x.Mode == "managed_worktree" {
					why = "already_selected"
				}
			case x.Mode != "managed_worktree":
				why = "workspace_not_selected"
			case a == "discard" && v.protected:
				why = "recovery_points_protected"
			case a == "setup":
				why = reason
				if data, _ := out["binding"].(map[string]any); data["script_approved"] != true {
					why = "script_approval_required"
				}
			}
		}
		actions[a] = restoreChoice{Allowed: why == "", Reason: why}
	}
	if actions["merge"].Allowed {
		if err := worktree.CheckBaseline(ctx, v.project.RootPath); err != nil {
			actions["merge"] = restoreChoice{Reason: workspaceCode(err)}
		}
	}
	out["actions"] = actions
	return out
}
func (s *Server) verifyWorkspace(ctx context.Context, v workspaceState) (*worktree.Info, error) {
	b := v.binding
	rev, err := s.store.ProjectBindingRevision(ctx, b.ProjectID)
	if err != nil || rev != b.ProjectBindingRevision {
		return nil, worktree.ErrIdentity
	}
	owner, scope, err := s.store.ManagedRoot(ctx, b.WorktreeIdentity)
	if err != nil || owner != b.ProjectID || scope != b.Scope {
		return nil, worktree.ErrIdentity
	}
	x, err := s.worktreeManager().Verify(ctx, b.ProjectID, v.project.RootPath, b.Scope)
	if err != nil || x.CanonicalRoot != b.CanonicalRoot || x.WorktreeIdentity != b.WorktreeIdentity || x.RepositoryIdentity != b.RepositoryIdentity || x.RepositoryRoot != b.RepositoryRoot || x.CommonDir != b.CommonDir {
		return nil, worktree.ErrIdentity
	}
	return x, nil
}
func (s *Server) workspaceStatus(w http.ResponseWriter, r *http.Request) {
	v, code := s.workspaceState(r.Context(), r.URL.Query().Get("project_id"), r.PathValue("id"))
	if code != "" {
		workspaceError(w, code, nil)
		return
	}
	if v.idleReason == "" && s.engine.CheckWorkspaceIdle(r.Context(), v.project.ID, v.conversation.ID) != nil {
		v.idleReason = "conversation_busy"
	}
	writeJSON(w, 200, s.workspaceDTO(r.Context(), v))
}
func (s *Server) workspaceReceipt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	byRequest := id == ""
	if byRequest {
		id = r.PathValue("request")
	}
	op, err := s.store.ExecutionOperation(r.Context(), id, byRequest)
	if err != nil || op.ConversationID == "" || op.State == "preview" {
		workspaceError(w, "operation_not_found", nil)
		return
	}
	writeJSON(w, 200, operationDTO(op))
}
func operationDTO(op store.ExecutionOperation) map[string]any {
	out := map[string]any{}
	if op.ResultJSON != "" {
		_ = json.Unmarshal([]byte(op.ResultJSON), &out)
	}
	if out == nil {
		out = map[string]any{}
	}
	out["state"] = op.State
	out["operation_id"] = op.ID
	out["action"] = op.Action
	out["project_id"] = op.ProjectID
	out["conversation_id"] = op.ConversationID
	out["binding_id"] = op.BindingID
	out["generation"] = op.Generation
	if op.ErrorCode != "" {
		out["reason"] = op.ErrorCode
	}
	return out
}
func (s *Server) workspaceMutation(w http.ResponseWriter, r *http.Request, route string) {
	if !s.restoreAuth(w, r) {
		return
	}
	var req workspaceRequest
	if !req.parse(w, r, route) {
		workspaceError(w, "invalid_request", nil)
		return
	}
	admitted, ok := s.publications.Begin()
	if !ok {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	defer admitted()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	id := r.PathValue("id")
	digest := fileVersion([]byte(jsonString([]any{id, route, req})))
	if req.RequestID != "" {
		op, err := s.store.ExecutionOperation(ctx, req.RequestID, true)
		if err == nil {
			if op.RequestDigest != digest || op.ConversationID != id || op.ProjectID != req.ProjectID {
				workspaceError(w, "request_id_reused", nil)
				return
			}
			writeJSON(w, 200, operationDTO(op))
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			workspaceError(w, "workspace_storage_unavailable", nil)
			return
		}
	}
	v, code := s.workspaceState(ctx, req.ProjectID, id)
	if code != "" {
		workspaceError(w, code, nil)
		return
	}
	if v.conversation.LoopID != "" || remoteProject(v.project) || v.conversation.Archived || v.unsupported == "unsupported_workspace" {
		workspaceError(w, v.unsupported, nil)
		return
	}
	if *req.Revision != v.selection.Ref.SelectionRevision {
		workspaceError(w, "stale_selection", nil)
		return
	}
	if v.idleReason != "" {
		workspaceError(w, v.idleReason, nil)
		return
	}
	leave, ok := s.workspaceClaim(v, route, req.Action)
	if !ok {
		workspaceError(w, "workspace_busy", nil)
		return
	}
	defer leave()
	admitted()
	var release func()
	var err error
	if req.Action == "merge" && route == "finish" {
		ids, reason := s.restoreAliases(ctx, req.ProjectID, v.project.RootPath)
		if reason != "" {
			workspaceError(w, "workspace_busy", nil)
			return
		}
		release, err = s.engine.AcquireRestoreFence(ctx, ids)
	} else {
		release, err = s.engine.AcquireWorkspaceFence(ctx, req.ProjectID, id)
	}
	if err != nil {
		workspaceError(w, "conversation_busy", nil)
		return
	}
	defer release()
	if route == "switch" {
		s.switchWorkspace(ctx, w, v, req, digest)
		return
	}
	if req.BindingID == "" || v.binding.ID != req.BindingID || v.binding.Generation != req.Generation || v.selection.Ref.BindingID != req.BindingID {
		workspaceError(w, "workspace_binding_changed", nil)
		return
	}
	if _, err = s.verifyWorkspace(ctx, v); err != nil {
		workspaceError(w, "workspace_binding_changed", nil)
		return
	}
	switch route {
	case "finish-preview":
		s.previewFinish(ctx, w, v, req)
	case "finish":
		s.finishWorkspace(ctx, w, v, req, digest)
	case "setup":
		s.setupWorkspace(ctx, w, v, req, digest)
	}
}

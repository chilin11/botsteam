package api

import (
	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
)

// Reconciliation never publishes files. A second explicit request must match
// the last persisted inspection, including changes to a displaced open inode.
func (s *Server) handleRestoreReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.restoreAuth(w, r) {
		return
	}
	var project, id string
	var confirm bool
	if !decodeNotificationObject(w, r, map[string]any{"project_id": &project, "reconciliation_id": &id, "confirm": &confirm}) || project == "" || confirm != (id != "") {
		restoreError(w, "invalid_request")
		return
	}
	if !s.publications.mu.TryLock() {
		restoreError(w, "restore_in_progress")
		return
	}
	defer s.publications.mu.Unlock()
	ctx := r.Context()
	o, err := s.store.RestoreOperation(ctx, r.PathValue("id"), false)
	var m restoreManifest
	if err != nil || o.ProjectID != project || o.RequestID == "" || json.Unmarshal([]byte(o.Manifest), &m) != nil || len(m.Files) == 0 || len(m.Files) > restoreLimit {
		restoreError(w, "operation_not_found")
		return
	}
	t, err := s.store.GetTask(ctx, o.TaskID)
	if err != nil || t == nil || t.ParentID != "" || t.ProjectID != project || t.ConversationID != m.ConversationID || !store.Terminal(t.Status) || s.engine == nil || s.engine.UnattendedTask(ctx, t) {
		restoreError(w, "unsupported_workspace")
		return
	}
	p, err := s.store.GetProject(ctx, project)
	if err != nil || p == nil || remoteProject(p) || core.IsDirectorylessProject(p) || !restoreSupported || !filepath.IsAbs(p.RootPath) {
		restoreError(w, "unsupported_workspace")
		return
	}
	binding, err := s.restoreBinding(ctx, t, true)
	if err != nil || binding == nil && m.ExecutionID != "" {
		restoreError(w, "workspace_binding_changed")
		return
	}
	if binding != nil {
		if binding.ID != m.ExecutionID || binding.Generation != m.Generation || binding.WorktreeIdentity != o.Identity {
			restoreError(w, "workspace_binding_changed")
			return
		}
		p.RootPath = binding.CanonicalRoot
	}
	root, err := filepath.EvalSymlinks(p.RootPath)
	if err != nil {
		restoreError(w, "workspace_unavailable")
		return
	}
	ids, reason := s.restoreAliases(ctx, project, root)
	if reason != "" {
		restoreError(w, reason)
		return
	}
	if s.workspaceGate.busy(project, root) {
		restoreError(w, "restore_in_progress")
		return
	}
	release, err := s.engine.AcquireRestoreFence(ctx, ids)
	if err != nil {
		restoreError(w, "active_sessions_running")
		return
	}
	defer release()
	if o.State == "applying" || o.State == "prepared" || o.State == "preparing" {
		o, err = s.store.InterruptRestore(ctx, o.ID)
		if err != nil {
			restoreError(w, "operation_status_unknown")
			return
		}
	}
	if o.State != "needs_reconciliation" {
		restoreError(w, "reconciliation_not_required")
		return
	}
	settled := false
	if binding != nil && binding.State != core.BindingQuarantined {
		var releaseLease func() error
		ctx, releaseLease, err = s.acquireRestoreBinding(ctx, binding, m.Head)
		if err != nil {
			restoreError(w, "workspace_busy")
			return
		}
		binding = ctx.Value(restoreLeaseKey{}).(*core.ExecutionBinding)
		defer func() {
			if !settled {
				_ = releaseLease()
			}
		}()
	}
	revision, err := s.store.ProjectBindingRevision(ctx, project)
	if err != nil || revision != m.Binding {
		restoreError(w, "workspace_binding_changed")
		return
	}
	st, err := gitref.InspectRestore(ctx, root)
	if err != nil || st.Identity != o.Identity || st.Head != m.Head || st.Index != m.Index {
		restoreError(w, "workspace_binding_changed")
		return
	}
	if gitref.VerifyRecovery(ctx, root, o.ID, m.Current, m.Target) != nil {
		restoreError(w, "recovery_unavailable")
		return
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		key := strings.ToLower(f.Path)
		if !validTurnPatchPath(f.Path) || seen[key] || s.checkFilePath(root, f.Path, binding != nil) != nil {
			restoreError(w, "unsupported_file_type")
			return
		}
		seen[key] = true
		defer lockLocalFile(root, f.Path)()
	}
	vault, err := s.recoveryVault(ctx, root)
	if err != nil {
		restoreError(w, "recovery_storage_unavailable")
		return
	}
	defer vault.Close()
	files := make([]store.RestoreComparison, 0, len(m.Files))
	for _, f := range m.Files {
		c, err := compareRestore(root, vault, o.ID, f)
		if err != nil {
			restoreError(w, "reconciliation_unavailable")
			return
		}
		files = append(files, c)
	}
	if !confirm {
		id = "rc_" + secret()
	}
	if !s.restoreLeaseValid(ctx) {
		restoreError(w, "workspace_binding_changed")
		return
	}
	oid, _, _ := strings.Cut(m.Head, ":")
	if err := s.store.ReconcileBoundRestore(ctx, o, id, files, confirm, binding, oid); err != nil {
		if err == store.ErrReconciliationChanged {
			restoreError(w, "reconciliation_changed")
		} else {
			restoreError(w, "operation_status_unknown")
		}
		return
	}
	response := map[string]any{"operation_id": o.ID, "task_id": o.TaskID, "project_id": project, "state": o.State, "reconciliation_id": id, "released": confirm, "files": files, "expires_in": 300}
	if confirm {
		settled = true
		o.State, o.Report = "reconciled", files
		receipt := restoreReceipt(o)
		response["state"], response["paths"], response["applied"] = receipt.State, receipt.Paths, receipt.Applied
		if len(receipt.PreservedObjects) > 0 {
			response["preserved_objects"] = receipt.PreservedObjects
		}
	}
	writeJSON(w, 200, response)
}

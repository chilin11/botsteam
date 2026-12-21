package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"botsteam/internal/fileidentity"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

func (s *Server) registerRestoreRoutes() {
	s.mux.HandleFunc("GET /api/tasks/{id}/restore-capabilities", s.handleRestoreCapabilities)
	s.mux.HandleFunc("POST /api/tasks/{id}/restore-preview", s.handleRestorePreview)
	s.mux.HandleFunc("POST /api/tasks/{id}/restore", s.handleRestore)
	s.mux.HandleFunc("POST /api/tasks/{id}/restore/undo", s.handleRestore)
	s.mux.HandleFunc("GET /api/restore-operations/{id}", s.handleRestoreStatus)
	s.mux.HandleFunc("POST /api/restore-operations/{id}/reconcile", s.handleRestoreReconcile)
	s.mux.HandleFunc("GET /api/restore-operations/by-request/{request}", s.handleRestoreStatus)
}
func (s *Server) restoreAuth(w http.ResponseWriter, r *http.Request) bool {
	if auth := r.Header.Get("Authorization"); auth != "" && !equal(auth, "Bearer "+s.security.token) || !equal(r.Header.Get("X-Botsteam-CSRF"), s.security.csrf) {
		writeError(w, 403, "CSRF token required")
		return false
	}
	return true
}
func restoreError(w http.ResponseWriter, reason string) {
	code := 409
	switch reason {
	case "turn_not_found", "operation_not_found":
		code = 404
	case "active_sessions_running", "active_command_jobs", "restore_in_progress":
		code = 423
	case "invalid_request":
		code = 400
	}
	writeJSON(w, code, map[string]string{"error": reason, "reason": reason})
}
func (s *Server) handleRestoreCapabilities(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project_id")
	if project == "" {
		restoreError(w, "invalid_request")
		return
	}
	plan := s.planRestore(r.Context(), r.PathValue("id"), project, "", "", "")
	if plan.Reason == "turn_not_found" {
		restoreError(w, plan.Reason)
		return
	}
	writeJSON(w, 200, plan)
}
func (s *Server) handleRestorePreview(w http.ResponseWriter, r *http.Request) {
	if !s.restoreAuth(w, r) {
		return
	}
	var project, scope, path, recovery string
	if !decodeNotificationObject(w, r, map[string]any{"project_id": &project, "scope": &scope, "path": &path, "recovery_id": &recovery}) || project == "" || !(recovery != "" && scope == "" && path == "" || recovery == "" && (scope == "file" && validTurnPatchPath(path) || scope == "turn" && path == "")) {
		restoreError(w, "invalid_request")
		return
	}
	v := s.planRestore(r.Context(), r.PathValue("id"), project, scope, path, recovery)
	if v.Reason != "" {
		restoreError(w, v.Reason)
		return
	}
	raw, err := json.Marshal(v.manifest)
	if err != nil {
		restoreError(w, "invalid_request")
		return
	}
	o := store.RestoreOperation{ID: "rp_" + secret(), ProjectID: project, TaskID: v.TaskID, Identity: v.identity, Manifest: string(raw)}
	var diffs []*fileDiff
	for _, f := range v.Files {
		d, err := buildFileDiff(f.Path, f.target, f.TargetExists, false, f.current, f.CurrentExists, false)
		if err != nil {
			restoreError(w, "unsupported_file_type")
			return
		}
		d.Baseline = "current_to_before"
		if recovery != "" {
			d.Baseline = "current_to_recovery"
		}
		if len(v.Files) > 1 {
			d.Diff = ""
		}
		diffs = append(diffs, d)
	}
	if err := s.store.SaveRestorePreview(r.Context(), o); err != nil {
		restoreError(w, "recovery_storage_unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"task_id": o.TaskID, "project_id": project, "scope": v.manifest.Scope, "preview_id": o.ID, "recovery_id": recovery, "expires_in": 300, "files": v.Files, "diffs": diffs})
}

type restoreResult struct {
	store.RestoreOperation
	RecoveryID          string                    `json:"recovery_id,omitempty"`
	UndoOf              string                    `json:"undo_of,omitempty"`
	Scope               string                    `json:"scope"`
	Paths               []string                  `json:"paths"`
	EvidenceInvalidated bool                      `json:"evidence_invalidated"`
	Files               []store.RestoreComparison `json:"files,omitempty"`
	PreservedObjects    []string                  `json:"preserved_objects,omitempty"`
}

func restoreReceipt(o store.RestoreOperation) restoreResult {
	var m restoreManifest
	_ = json.Unmarshal([]byte(o.Manifest), &m)
	out := restoreResult{RestoreOperation: o, Scope: m.Scope, UndoOf: m.RecoveryID, EvidenceInvalidated: o.State == "committed" || o.State == "needs_reconciliation" || o.State == "reconciled"}
	if o.State == "committed" || o.State == "needs_reconciliation" || o.State == "prepared" || o.State == "applying" {
		out.RecoveryID = o.ID
	}
	if o.State == "reconciled" {
		out.Applied = 0
		out.Paths = []string{}
		for _, f := range o.Report {
			if f.Status == "applied" {
				out.Applied++
				out.Paths = append(out.Paths, f.Path)
			}
			if f.Preservation == "confirmed" && f.PreservedObject != "" {
				out.PreservedObjects = append(out.PreservedObjects, f.PreservedObject)
			} else if f.PreservedObject != "" {
				// Legacy reports did not distinguish a staged target.
				f.Preservation, f.PreservedObject, f.PreservedHash = "unknown", "", ""
			}
			out.Files = append(out.Files, f)
		}
		return out
	}
	for _, f := range m.Files {
		out.Paths = append(out.Paths, f.Path)
	}
	if o.State == "committed" || o.State == "needs_reconciliation" {
		for i, f := range m.Files {
			if f.CurrentExists && i < o.Applied {
				object := restoreTempName(o.ID, f.Path)
				if m.Staged && f.TargetExists {
					object += exchangedSuffix
				}
				out.PreservedObjects = append(out.PreservedObjects, object)
			}
		}
	}
	return out
}
func (s *Server) handleRestoreStatus(w http.ResponseWriter, r *http.Request) {
	id, byRequest := r.PathValue("id"), false
	if id == "" {
		id, byRequest = r.PathValue("request"), true
	}
	o, err := s.store.RestoreOperation(r.Context(), id, byRequest)
	if err != nil || o.State == "preview" {
		restoreError(w, "operation_not_found")
		return
	}
	writeJSON(w, 200, restoreReceipt(o))
}
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if !s.restoreAuth(w, r) {
		return
	}
	var project, preview, request, recovery, scope, path string
	if !decodeNotificationObject(w, r, map[string]any{"project_id": &project, "preview_id": &preview, "request_id": &request, "recovery_id": &recovery, "scope": &scope, "path": &path}) || project == "" || preview == "" || request == "" || !notificationReference(request) || strings.HasSuffix(r.URL.Path, "/undo") != (recovery != "") {
		restoreError(w, "invalid_request")
		return
	}
	ctx := r.Context()
	o, err := s.store.RestoreOperation(ctx, preview, false)
	var m restoreManifest
	if err != nil || o.ProjectID != project || o.TaskID != r.PathValue("id") || json.Unmarshal([]byte(o.Manifest), &m) != nil || len(m.Files) == 0 || m.RecoveryID != recovery || scope != "" && scope != m.Scope || path != "" && (m.Scope != "file" || m.Files[0].Path != path) {
		restoreError(w, "preview_mismatch")
		return
	}
	if o.RequestID != "" {
		if o.RequestID != request {
			restoreError(w, "preview_already_used")
			return
		}
		code := 409
		if o.State == "committed" {
			code = 200
		}
		writeJSON(w, code, restoreReceipt(o))
		return
	}
	if !s.publications.mu.TryLock() {
		restoreError(w, "restore_in_progress")
		return
	}
	defer s.publications.mu.Unlock()
	if m.Scope == "file" {
		path = m.Files[0].Path
	}
	v := s.planRestore(ctx, o.TaskID, project, m.Scope, path, recovery)
	if v.Reason != "" {
		restoreError(w, v.Reason)
		return
	}
	if s.workspaceGate.busy(project, v.root) {
		restoreError(w, "restore_in_progress")
		return
	}
	unlock, err := s.engine.AcquireRestoreFence(ctx, v.aliases)
	if err != nil {
		restoreError(w, "active_sessions_running")
		return
	}
	defer unlock()
	ctx, releaseLease, err := s.acquireRestoreBinding(ctx, v.execution, m.Head)
	if err != nil {
		restoreError(w, "workspace_busy")
		return
	}
	defer releaseLease()
	var locked []string
	for _, f := range v.Files {
		key := fileidentity.Local(filepath.Join(v.root, f.Path))
		for _, other := range locked {
			if fileidentity.Equal(key, other) {
				restoreError(w, "unsupported_file_type")
				return
			}
		}
		locked = append(locked, key)
		defer lockLocalFile(v.root, f.Path)()
	}
	fresh := s.planRestore(ctx, o.TaskID, project, m.Scope, path, recovery)
	if fresh.Reason != "" {
		restoreError(w, fresh.Reason)
		return
	}
	data, err := json.Marshal(fresh.manifest)
	if err != nil || string(data) != o.Manifest || fresh.identity != o.Identity || !slices.Equal(fresh.aliases, v.aliases) {
		restoreError(w, "preview_mismatch")
		return
	}
	vault, err := s.recoveryVault(ctx, fresh.root)
	if err != nil {
		restoreError(w, "recovery_storage_unavailable")
		return
	}
	defer vault.Close()
	for _, f := range fresh.Files {
		if !sameRestoreVolume(vault, filepath.Join(fresh.root, filepath.Dir(f.Path))) {
			restoreError(w, "recovery_storage_unavailable")
			return
		}
	}
	o.RequestID = request
	if err := s.store.ClaimRestore(ctx, o); err != nil {
		restoreError(w, "preview_expired_or_request_conflict")
		return
	}
	o.State = "preparing"
	// A dropped HTTP connection must not abandon a half-published transaction.
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	advance := func(state, reason string) bool {
		from := o.State
		o.State = state
		o.Reason = reason
		var event any
		if state == "committed" {
			event = restoreReceipt(o)
		}
		if err := s.store.AdvanceRestore(work, o, from, event); err != nil {
			rescue, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if recovered, err := s.store.InterruptRestore(rescue, o.ID); err == nil {
				code := 409
				if recovered.State == "committed" {
					code = 200
				}
				writeJSON(w, code, restoreReceipt(recovered))
				return false
			}
			writeJSON(w, 503, map[string]string{"error": "operation_status_unknown", "operation_id": o.ID, "request_id": o.RequestID})
			return false
		}
		return true
	}
	fail := func(reason string, uncertain bool) {
		state := "rejected"
		if uncertain || o.Applied > 0 {
			state = "needs_reconciliation"
		}
		if advance(state, reason) {
			writeJSON(w, 409, restoreReceipt(o))
		}
	}
	if err := gitref.ProtectRecovery(work, fresh.root, o.ID, m.Current, m.Target); err != nil {
		fail("recovery_storage_unavailable", false)
		return
	}
	if !advance("prepared", "") {
		return
	}
	for _, f := range fresh.Files {
		if f.CurrentExists {
			object := restoreTempName(o.ID, f.Path)
			if f.TargetExists {
				object += exchangedSuffix
			}
			if err := s.store.ReserveRetainedFile(work, object, o.ID, f.Path, 0); err != nil {
				fail("recovery_storage_unavailable", false)
				return
			}
		}
		if reason := checkRestoreFile(fresh.root, f); reason != "" {
			fail(reason, false)
			return
		}
	}
	for _, f := range fresh.Files {
		st, err := gitref.InspectRestore(work, fresh.root)
		if err != nil || st.Identity != o.Identity || st.Index != m.Index || st.Head != m.Head {
			fail("workspace_binding_changed", false)
			return
		}
		if !advance("applying", "") {
			return
		}
		if !s.restoreLeaseValid(work) {
			fail("workspace_binding_changed", true)
			return
		}
		if reason := publishRestore(fresh.root, f, vault, restoreTempName(o.ID, f.Path)); reason != "" {
			fail(reason, reason == "concurrent_edit_preserved" || reason == "cleanup_unconfirmed")
			return
		}
		o.Applied++
	}
	for _, f := range fresh.Files {
		f.CurrentHash, f.CurrentExists = f.TargetHash, f.TargetExists
		if reason := checkRestoreFile(fresh.root, f); reason != "" {
			fail(reason, true)
			return
		}
	}
	st, err := gitref.InspectRestore(work, fresh.root)
	if err != nil || st.Identity != o.Identity || st.Index != m.Index || st.Head != m.Head || gitref.VerifyRecovery(work, fresh.root, o.ID, m.Current, m.Target) != nil {
		fail("postcondition_unconfirmed", true)
		return
	}
	if !s.restoreLeaseValid(work) {
		fail("workspace_binding_changed", true)
		return
	}
	if !advance("committed", "") {
		return
	}
	if releaseLease() != nil {
		writeJSON(w, 503, map[string]string{"error": "operation_status_unknown", "operation_id": o.ID})
		return
	}
	writeJSON(w, 200, restoreReceipt(o))
}

const exchangedSuffix = ".exchanged"

func restoreTempName(id, path string) string {
	return ".botsteam-restore-" + id + "-" + fileVersion([]byte(path))[:16]
}

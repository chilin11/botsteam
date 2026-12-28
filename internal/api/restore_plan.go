package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/fileidentity"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

const restoreLimit = 64

type restoreChoice struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}
type restoreFile struct {
	restoreChoice
	Path            string `json:"path"`
	Action          string `json:"action"`
	Mode            uint32 `json:"mode"`
	CurrentHash     string `json:"current_sha256"`
	TargetHash      string `json:"target_sha256"`
	CurrentExists   bool   `json:"current_exists"`
	TargetExists    bool   `json:"target_exists"`
	current, target []byte
}
type restoreManifest struct {
	ExecutionID                                  string `json:"execution_id,omitempty"`
	Generation                                   int64  `json:"generation,omitempty"`
	WorkspaceRev                                 int64  `json:"workspace_revision,omitempty"`
	Staged                                       bool   `json:"staged,omitempty"`
	Revision                                     int64  `json:"revision"`
	Scope                                        string `json:"scope"`
	RecoveryID                                   string `json:"recovery_id,omitempty"`
	Current, Target, Head, Index, ConversationID string
	Binding                                      int64
	Files                                        []restoreFile `json:"files"`
}
type restorePlan struct {
	execution      *core.ExecutionBinding
	OperationID    string        `json:"operation_id,omitempty"`
	TaskID         string        `json:"task_id"`
	ProjectID      string        `json:"project_id"`
	SnapshotState  string        `json:"snapshot_state"`
	WholeTurn      restoreChoice `json:"whole_turn"`
	Files          []restoreFile `json:"files"`
	Reason         string        `json:"reason,omitempty"`
	root, identity string
	aliases        []string
	manifest       restoreManifest
}

func (v *restorePlan) deny(reason string) *restorePlan {
	v.Reason = reason
	v.WholeTurn = restoreChoice{Reason: reason}
	return v
}
func (s *Server) restoreAliases(ctx context.Context, id, root string) ([]string, string) {
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, "workspace_unavailable"
	}
	ids := []string{id}
	for _, p := range projects {
		if p.ID == id || remoteProject(&p) || p.RootPath == "" {
			continue
		}
		other := fileidentity.Local(p.RootPath)
		rel, err := filepath.Rel(root, other)
		rev, re := filepath.Rel(other, root)
		if fileidentity.Equal(root, other) || err == nil && filepath.IsLocal(rel) || re == nil && filepath.IsLocal(rev) {
			ids = append(ids, p.ID)
		}
	}
	for _, alias := range ids {
		if active, err := s.store.RestoreActive(ctx, alias); err != nil || active {
			return nil, "active_sessions_running"
		}
		if active, err := s.store.HasActiveCommandJobs(ctx, alias); err != nil || active || localPreviews.Status("local:"+alias).Running {
			return nil, "active_command_jobs"
		}
	}
	return ids, ""
}
func (s *Server) planRestore(ctx context.Context, taskID, project, scope, path, recovery string) *restorePlan {
	v := &restorePlan{TaskID: taskID, ProjectID: project, SnapshotState: "incomplete", Files: []restoreFile{}}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil || t.ParentID != "" || t.ProjectID != project {
		return v.deny("turn_not_found")
	}
	if s.engine == nil || s.engine.UnattendedTask(ctx, t) {
		return v.deny("unsupported_workspace")
	}
	p, err := s.store.GetProject(ctx, project)
	if err != nil || p == nil || remoteProject(p) || core.IsDirectorylessProject(p) || !filepath.IsAbs(p.RootPath) || !restoreSupported {
		return v.deny("unsupported_workspace")
	}
	v.execution, err = s.restoreBinding(ctx, t, false)
	if err != nil {
		return v.deny("workspace_binding_changed")
	}
	if v.execution != nil {
		p.RootPath = v.execution.CanonicalRoot
	}
	root, err := filepath.EvalSymlinks(p.RootPath)
	if err != nil {
		return v.deny("workspace_unavailable")
	}
	v.root = root
	if v.OperationID, err = s.store.PendingRestore(ctx, project); err != nil || v.OperationID != "" {
		return v.deny("restore_in_progress")
	}
	if !gitref.IsGitWorkTree(ctx, root) {
		return v.deny("not_git_repository")
	}
	ids, reason := s.restoreAliases(ctx, project, root)
	if reason != "" {
		return v.deny(reason)
	}
	v.aliases = ids
	if !store.Terminal(t.Status) {
		return v.deny("active_sessions_running")
	}
	a, b, err := s.store.TurnBoundaries(ctx, taskID)
	if err != nil || a.Identity == "" || b.Identity == "" {
		return v.deny("snapshot_incomplete")
	}
	st, err := gitref.InspectRestore(ctx, root)
	if err != nil {
		return v.deny("index_changed")
	}
	v.identity = st.Identity
	revision, err := s.store.ProjectBindingRevision(ctx, project)
	if err != nil || revision != a.Binding || revision != b.Binding || a.Identity != st.Identity || b.Identity != st.Identity {
		return v.deny("workspace_binding_changed")
	}
	if a.Head != st.Head || b.Head != st.Head {
		return v.deny("head_changed")
	}
	if a.Index != st.Index || b.Index != st.Index {
		return v.deny("index_changed")
	}
	if busy, err := s.store.RestoreBusy(ctx, st.Identity); err != nil || busy {
		return v.deny("restore_in_progress")
	}
	m := restoreManifest{Staged: true, Current: b.Tree, Target: a.Tree, Scope: scope, RecoveryID: recovery, Head: st.Head, Index: st.Index, Binding: revision, ConversationID: t.ConversationID}
	if v.execution != nil {
		if st.Identity != v.execution.WorktreeIdentity || !st.Detached || !st.Linked {
			return v.deny("workspace_binding_changed")
		}
		m.ExecutionID = v.execution.ID
		m.Generation = v.execution.Generation
		m.WorkspaceRev = v.execution.WorkspaceRev
	}
	m.Revision, err = s.store.RestoreRevision(ctx, st.Identity)
	if err != nil {
		return v.deny("recovery_storage_unavailable")
	}
	if recovery == "" {
		before, after, err := gitref.ReviewTrees(ctx, root, taskID)
		if err != nil || before != a.Tree || after != b.Tree {
			return v.deny("snapshot_incomplete")
		}
	} else {
		if used, err := s.store.RecoveryConsumed(ctx, recovery); err != nil || used {
			return v.deny("recovery_unavailable")
		}
		op, err := s.store.RestoreOperation(ctx, recovery, false)
		var old restoreManifest
		if err != nil || op.TaskID != taskID || op.ProjectID != project || op.Identity != st.Identity || op.State != "committed" || json.Unmarshal([]byte(op.Manifest), &old) != nil || old.RecoveryID != "" || old.Current != b.Tree || old.Target != a.Tree || len(old.Files) == 0 || gitref.VerifyRecovery(ctx, root, recovery, old.Current, old.Target) != nil {
			return v.deny("recovery_unavailable")
		}
		m.Current, m.Target, m.Scope = old.Target, old.Current, old.Scope
		scope = m.Scope
		if scope == "file" {
			path = old.Files[0].Path
		}
	}
	v.SnapshotState = "sealed"
	v.WholeTurn = restoreChoice{Reason: "shared_workspace_read_only_turn_diff"}
	managed := false
	if st.Linked {
		v.WholeTurn.Reason = "unmanaged_worktree"
		owner, key, err := s.store.ManagedRoot(ctx, st.Identity)
		if err == nil && st.Detached && s.isManagedPath(root, owner, key) {
			managed = true
			var safety *engine.WorkspaceSafety
			if v.execution != nil {
				safety, err = s.engine.CheckBoundRestoreSafety(ctx, *v.execution)
			} else {
				safety, err = s.engine.CheckWorkspaceSafety(ctx, project, t.ConversationID)
			}
			if err == nil && safety.SafeToRollback && len(ids) == 1 {
				v.WholeTurn = restoreChoice{Allowed: true}
			} else {
				v.WholeTurn.Reason = "shared_directory_has_other_writers"
			}
		}
	}
	if v.execution != nil && !v.WholeTurn.Allowed {
		return v.deny(v.WholeTurn.Reason)
	}
	if scope == "turn" && !v.WholeTurn.Allowed {
		return v.deny(v.WholeTurn.Reason)
	}
	changes, err := gitref.ReviewChanges(ctx, root, a.Tree, b.Tree)
	if err != nil {
		return v.deny("snapshot_incomplete")
	}
	if len(changes) == 0 {
		return v.deny("no_changes")
	}
	if len(changes) > restoreLimit && scope != "file" {
		return v.deny("manifest_too_large")
	}
	if v.execution != nil && s.store.VerifyRestoreRuns(ctx, taskID, *v.execution) != nil {
		return v.deny("untracked_or_external_edits")
	}
	chains, err := s.store.NativePublications(ctx, taskID)
	if err != nil {
		return v.deny("untracked_or_external_edits")
	}
	// Unconfirmed writes can be absent from the Git diff (ignored files or net-zero edits).
	if v.WholeTurn.Allowed && hasUnconfirmedPublication(chains) {
		v.WholeTurn = restoreChoice{Reason: "untracked_or_external_edits"}
		if scope == "turn" {
			return v.deny(v.WholeTurn.Reason)
		}
	}
	unsafe, err := s.store.HasUnsafeEffects(ctx, taskID)
	if err != nil {
		return v.deny("untracked_or_external_edits")
	}
	beforeModes, err := gitref.RestoreModes(ctx, root, a.Tree)
	if err != nil {
		return v.deny("snapshot_incomplete")
	}
	afterModes, err := gitref.RestoreModes(ctx, root, b.Tree)
	if err != nil {
		return v.deny("snapshot_incomplete")
	}
	paths := make([]string, 0, len(changes))
	for _, c := range changes {
		if scope != "file" || c.Path == path {
			paths = append(paths, c.Path)
		}
	}
	if len(paths) == 0 {
		return v.deny("path_not_in_turn")
	}
	rawPaths, err := gitref.RawRestorePaths(ctx, root, paths)
	if err != nil {
		return v.deny("untrusted_content_conversion")
	}
	seen := map[string]bool{}
	for _, c := range changes {
		if scope == "file" && c.Path != path {
			continue
		}
		f := restoreFile{Path: c.Path, Action: "replace"}
		key := strings.ToLower(c.Path)
		switch {
		case !validTurnPatchPath(c.Path) || !utf8.ValidString(c.Path) || c.Binary || seen[key] || permissions.ClassifyPath(c.Path) != permissions.PathNormal || privatePath.MatchString(c.Path) || strings.Contains("/"+key+"/", "/.git/"):
			f.Reason = "unsupported_file_type"
		case !rawPaths[c.Path]:
			f.Reason = "untrusted_content_conversion"
		case unsafe:
			f.Reason = "untracked_or_external_edits"
		default:
			f.Reason = s.prepareRestoreFile(ctx, root, &f, a.Tree, b.Tree, beforeModes[c.Path], afterModes[c.Path], chains[c.Path], recovery != "", managed)
		}
		seen[key] = true
		f.Allowed = f.Reason == ""
		if !f.Allowed && v.WholeTurn.Allowed {
			v.WholeTurn = restoreChoice{Reason: f.Reason}
		}
		v.Files = append(v.Files, f)
	}
	if scope != "" {
		for _, f := range v.Files {
			if !f.Allowed {
				return v.deny(f.Reason)
			}
		}
	}
	m.Files = v.Files
	v.manifest = m
	return v
}

func hasUnconfirmedPublication(chains map[string][]store.NativePublication) bool {
	for _, chain := range chains {
		for _, n := range chain {
			if !n.Published {
				return true
			}
		}
	}
	return false
}

func (s *Server) prepareRestoreFile(ctx context.Context, root string, f *restoreFile, a, b, modeA, modeB string, chain []store.NativePublication, undo, managed bool) string {
	if !managed && s.allowedFile(root, f.Path) != nil {
		return "unsupported_file_type"
	}
	validMode := func(m string) bool { return m == "100644" || m == "100755" }
	if modeA == "" && modeB == "" {
		return "unsupported_file_type"
	}
	if modeA != "" && !validMode(modeA) || modeB != "" && !validMode(modeB) || (modeA != "" && modeB != "" && modeA != modeB) {
		return "unsupported_file_type"
	}
	if len(chain) == 0 {
		return "untracked_or_external_edits"
	}
	old, exists, err := gitref.ReadReviewBlob(ctx, root, a, f.Path, maxFileBytes)
	if err != nil || exists != (modeA != "") {
		return "unsupported_file_type"
	}
	after, present, err := gitref.ReadReviewBlob(ctx, root, b, f.Path, maxFileBytes)
	if err != nil || present != (modeB != "") || !isText(old) || !isText(after) || credentialLine.Match(old) || credentialLine.Match(after) || auditSecret(string(old)) || auditSecret(string(after)) {
		return "unsupported_file_type"
	}
	effectiveMode := modeB
	if effectiveMode == "" {
		effectiveMode = modeA
	}
	hash, have := fileVersion(old), exists
	f.Mode = chain[0].Mode
	if f.Mode&^0777 != 0 || ((f.Mode&0100) != 0) != (effectiveMode == "100755") {
		return "unsupported_file_type"
	}
	for _, n := range chain {
		if !n.Published || n.BeforeExists != have || n.BeforeRawSHA256 != hash || n.Mode != f.Mode {
			return "untracked_or_external_edits"
		}
		have, hash = n.AfterExists, n.AfterRawSHA256
	}
	if have != present || hash != fileVersion(after) {
		return "untracked_or_external_edits"
	}
	f.current, f.target, f.CurrentExists, f.TargetExists = after, old, present, exists
	if undo {
		f.current, f.target, f.CurrentExists, f.TargetExists = old, after, exists, present
	}
	if !f.CurrentExists {
		f.Action = "create"
	} else if !f.TargetExists {
		f.Action = "remove"
	}
	f.CurrentHash, f.TargetHash = fileVersion(f.current), fileVersion(f.target)
	return checkRestoreFile(root, *f)
}

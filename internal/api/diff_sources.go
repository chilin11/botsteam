package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"botsteam/internal/engine"
	"botsteam/internal/gitref"
)

func (s *Server) registerEnhancementRoutes() {
	s.mux.HandleFunc("GET /api/diff/sources", s.handleDiffSources)
	s.mux.HandleFunc("GET /api/diff/commit", s.handleDiffCommitFiles)
	s.mux.HandleFunc("GET /api/pull-request", s.handlePullRequest)
	s.mux.HandleFunc("GET /api/projects/{id}/workspace-safety", s.handleWorkspaceSafety)
	s.mux.HandleFunc("GET /api/settings/idle-compaction", s.handleGetIdleCompaction)
	s.mux.HandleFunc("PUT /api/settings/idle-compaction", s.handleSetIdleCompaction)
	s.registerCommandOutputRoutes()
	s.registerWorktreeRoutes()
}

func computeSourceFileDiff(ctx context.Context, rootPath, name, source, taskID, commitSHA string) (*fileDiff, error) {
	baseRef, targetRef, baselineLabel, err := gitref.ResolveSourceRefs(ctx, rootPath, source, taskID, commitSHA)
	if err != nil {
		return nil, err
	}
	base, tracked, baseErr := gitref.ReadBlob(ctx, rootPath, baseRef, name, maxFileBytes)
	if baseErr != nil && !errors.Is(baseErr, gitref.ErrTooLarge) {
		return nil, baseErr
	}
	var current []byte
	var exists bool
	var curErr error
	if targetRef == "" {
		current, exists, curErr = readWorkingFile(rootPath, name)
	} else {
		current, exists, curErr = gitref.ReadBlob(ctx, rootPath, targetRef, name, maxFileBytes)
	}
	if curErr != nil && !errors.Is(curErr, errTooLarge) && !errors.Is(curErr, gitref.ErrTooLarge) {
		return nil, curErr
	}
	out, err := buildFileDiff(
		name,
		current, exists, errors.Is(curErr, errTooLarge) || errors.Is(curErr, gitref.ErrTooLarge),
		base, tracked, errors.Is(baseErr, gitref.ErrTooLarge),
	)
	if err != nil {
		return nil, err
	}
	out.Baseline = baselineLabel
	return out, nil
}

func (s *Server) handleDiffSources(w http.ResponseWriter, r *http.Request) {
	sealed, err := s.sealedManagedTurn(r)
	if err != nil {
		writeError(w, 409, "turn snapshot unavailable")
		return
	}
	if sealed != nil {
		ov := &gitref.SourcesOverview{IsGit: true, Uncommitted: []gitref.ChangeSummary{}, BranchFiles: []gitref.ChangeSummary{}, Commits: []gitref.CommitInfo{}}
		if !sealed.historical {
			ov, err = gitref.Overview(r.Context(), sealed.root, "")
			if err != nil {
				writeError(w, 400, "diff unavailable")
				return
			}
		}
		changes, err := gitref.ReviewChanges(r.Context(), sealed.root, sealed.before, sealed.after)
		if err != nil {
			writeError(w, 409, "turn snapshot unavailable")
			return
		}
		ov.HasTurnRef = true
		ov.TurnTaskID = sealed.TaskID
		ov.TurnChanges = make([]gitref.ChangeSummary, 0, len(changes))
		for _, c := range changes {
			ov.TurnChanges = append(ov.TurnChanges, c.ChangeSummary)
		}
		writeJSON(w, 200, ov)
		return
	}
	rootPath, err := s.viewRoot(r, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ov, err := gitref.Overview(r.Context(), rootPath, strings.TrimSpace(r.URL.Query().Get("task_id")))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleDiffCommitFiles(w http.ResponseWriter, r *http.Request) {
	rootPath, err := s.viewRoot(r, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sha := strings.TrimSpace(r.URL.Query().Get("sha"))
	files, err := gitref.CommitFiles(r.Context(), rootPath, sha)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sha": sha, "files": files})
}

func (s *Server) handleWorkspaceSafety(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	convID := strings.TrimSpace(r.URL.Query().Get("conversation_id"))
	target, err := s.viewTarget(r, projectID)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if target != nil {
		git, linked := gitref.WorktreeStatus(r.Context(), target.Root)
		busy, err := s.store.ExecutionBusy(r.Context(), target.Ref.BindingID)
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		busy = busy || ManagedPreviewActive(target.Ref.BindingID, target.Ref.Generation)
		status := engine.WorkspaceSafety{ProjectID: projectID, IsGit: git, IsWorktree: linked, Reason: "isolated_worktree", SafeToRollback: git && linked && !busy}
		if busy {
			status.Reason = "active_sessions_running"
			status.ActiveSessions = 1
		}
		writeJSON(w, 200, status)
		return
	}
	safety, err := s.engine.CheckWorkspaceSafety(r.Context(), projectID, convID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, safety)
}

func (s *Server) handleGetIdleCompaction(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.IdleCompactionConfig())
}

func (s *Server) handleSetIdleCompaction(w http.ResponseWriter, r *http.Request) {
	var req engine.IdleCompactionConfig
	if decode(r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid idle compaction config")
		return
	}
	saved, err := s.engine.SetIdleCompactionConfig(req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) sealedFileDiff(w http.ResponseWriter, r *http.Request, turn *turnReview) {
	path := r.URL.Query().Get("path")
	if !validTurnPatchPath(path) || blockedPath(path) || privatePath.MatchString(path) {
		writeError(w, 403, "allowed relative project file required")
		return
	}
	before, tracked, be := gitref.ReadReviewBlob(r.Context(), turn.root, turn.before, path, maxFileBytes)
	after, exists, ae := gitref.ReadReviewBlob(r.Context(), turn.root, turn.after, path, maxFileBytes)
	if be != nil && !errors.Is(be, gitref.ErrTooLarge) || ae != nil && !errors.Is(ae, gitref.ErrTooLarge) {
		writeError(w, 409, "turn snapshot unavailable")
		return
	}
	d, err := buildFileDiff(path, after, exists, ae != nil, before, tracked, be != nil)
	if err != nil {
		writeError(w, 400, "diff unavailable")
		return
	}
	if credentialLine.MatchString(d.Diff) || auditSecret(d.Diff) {
		writeError(w, 403, "private")
		return
	}
	d.Baseline = "turn_snapshot"
	writeJSON(w, 200, d)
}

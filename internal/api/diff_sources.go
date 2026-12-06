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
	rootPath, err := s.projectRoot(r, r.URL.Query().Get("project_id"))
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
	rootPath, err := s.projectRoot(r, r.URL.Query().Get("project_id"))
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

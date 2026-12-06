package api

import (
	"net/http"
	"path/filepath"
	"strings"

	"botsteam/internal/worktree"
)

func (s *Server) registerWorktreeRoutes() {
	s.mux.HandleFunc("GET /api/projects/{id}/worktrees", s.handleListWorktrees)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees", s.handleCreateWorktree)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees/approve-script", s.handleApproveWorktreeScript)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees/{scope}/run-setup", s.handleRunWorktreeSetup)
	s.mux.HandleFunc("DELETE /api/projects/{id}/worktrees/{scope}", s.handleDeleteWorktree)
}

func (s *Server) worktreeManager() *worktree.Manager {
	base := s.services.DataDir
	if base == "" {
		base = filepath.Dir(s.agentDir())
	}
	return worktree.NewManager(base)
}

func (s *Server) handleListWorktrees(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.worktreeManager().List(projectID, rootPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project_id": projectID, "worktrees": list})
}

func (s *Server) handleCreateWorktree(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Scope string `json:"scope"`
	}
	if decode(r, &req) != nil || strings.TrimSpace(req.Scope) == "" {
		writeError(w, http.StatusBadRequest, "scope required")
		return
	}
	info, err := s.worktreeManager().Ensure(r.Context(), projectID, rootPath, strings.TrimSpace(req.Scope))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleApproveWorktreeScript(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		ScriptSHA string `json:"script_sha"`
	}
	if decode(r, &req) != nil || strings.TrimSpace(req.ScriptSHA) == "" {
		writeError(w, http.StatusBadRequest, "script_sha required")
		return
	}
	ok, err := s.worktreeManager().ApproveScripts(projectID, rootPath, strings.TrimSpace(req.ScriptSHA))
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approved": ok, "script_sha": req.ScriptSHA})
}

func (s *Server) handleRunWorktreeSetup(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	scope := r.PathValue("scope")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	output, err := s.worktreeManager().RunApprovedSetup(r.Context(), projectID, rootPath, scope)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ran": true, "scope": scope, "output": output})
}

func (s *Server) handleDeleteWorktree(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	scope := r.PathValue("scope")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.worktreeManager().Remove(r.Context(), projectID, rootPath, scope); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true, "scope": scope})
}

package api

import (
	"botsteam/internal/store"
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/gitref"
	"botsteam/internal/worktree"
)

func (s *Server) registerWorktreeRoutes() {
	s.workspaceRoutes()
	s.mux.HandleFunc("GET /api/projects/{id}/worktrees", s.handleListWorktrees)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees", s.handleCreateWorktree)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees/approve-script", s.handleApproveWorktreeScript)
	s.mux.HandleFunc("POST /api/projects/{id}/worktrees/{scope}/run-setup", s.handleRunWorktreeSetup)
	s.mux.HandleFunc("DELETE /api/projects/{id}/worktrees/{scope}", s.handleDeleteWorktree)
}

func (s *Server) worktreeManager() *worktree.Manager {
	s.worktreeOnce.Do(func() {
		if s.services.Worktrees == nil && s.engine != nil {
			s.services.Worktrees = s.engine.Worktrees()
		}
		if s.services.Worktrees == nil {
			base := s.services.DataDir
			if base == "" {
				base = filepath.Dir(s.agentDir())
			}
			s.services.Worktrees = worktree.NewManager(base)
		}
	})
	return s.services.Worktrees
}

func (s *Server) handleListWorktrees(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	rootPath, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	known, err := s.store.ManagedScopes(r.Context(), projectID)
	if err != nil {
		writeError(w, 409, store.ErrExecutionChanged.Error())
		return
	}
	list, err := s.worktreeManager().List(projectID, rootPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	verified := list[:0]
	for _, info := range list {
		if known[info.Scope] == info.WorktreeIdentity {
			verified = append(verified, info)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"project_id": projectID, "worktrees": verified})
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
	scope := strings.TrimSpace(req.Scope)
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	info, err := s.ensureLegacy(r.Context(), projectID, rootPath, scope)
	if err != nil {
		writeError(w, 409, err.Error())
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
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	if !s.guardLegacyWorktree(w, r, projectID, rootPath, scope) {
		return
	}
	output, err := s.legacySetup(r.Context(), projectID, rootPath, scope)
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
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	if !s.guardLegacyWorktree(w, r, projectID, rootPath, scope) {
		return
	}
	if protected, err := s.store.ManagedRootProtected(r.Context(), projectID, scope); err != nil || protected {
		writeError(w, 409, "worktree has protected recovery points")
		return
	}
	if err := s.legacyRemove(r.Context(), projectID, rootPath, scope); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true, "scope": scope})
}

func (s *Server) isManagedPath(root, owner, scope string) bool {
	if s.services.DataDir == "" || filepath.Base(owner) != owner || filepath.Base(scope) != scope || !filepath.IsLocal(owner) || !filepath.IsLocal(scope) {
		return false
	}
	base, err := filepath.EvalSymlinks(s.services.DataDir)
	return err == nil && root == filepath.Join(base, "worktrees", owner, scope)
}

// Only a detached, host-created checkout can be a project inside DataDir.
// Never exempt its parent directory or any unregistered lookalike.
func (s *Server) registeredWorktree(root string) bool {
	if s.store == nil || s.services.DataDir == "" {
		return false
	}
	actual, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	owner, scope := filepath.Base(filepath.Dir(actual)), filepath.Base(actual)
	if !s.isManagedPath(actual, owner, scope) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if b, err := s.store.ExecutionScope(ctx, owner, scope); err == nil {
		if b.CanonicalRoot != actual || b.State != "ready" && b.State != "retained" && b.State != "leased" {
			return false
		}
		info, err := s.worktreeManager().Verify(ctx, owner, b.RepositoryRoot, scope)
		if err != nil || info.WorktreeIdentity != b.WorktreeIdentity || info.RepositoryIdentity != b.RepositoryIdentity {
			return false
		}
		o, k, err := s.store.ManagedRoot(ctx, b.WorktreeIdentity)
		return err == nil && o == owner && k == scope
	}
	st, err := gitref.InspectRestore(ctx, actual)
	if err != nil || !st.Linked || !st.Detached {
		return false
	}
	o, k, err := s.store.ManagedRoot(ctx, st.Identity)
	return err == nil && owner == o && scope == k
}

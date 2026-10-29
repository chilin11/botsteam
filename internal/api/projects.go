package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
)

func canonicalProjectRoot(path string) (string, error) {
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return "", fmt.Errorf("choose an existing local folder using its absolute path")
	}
	root, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("cannot open project folder: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("project path must be an existing directory")
	}
	return root, nil
}

func (s *Server) handleUpsertProject(w http.ResponseWriter, r *http.Request) {
	var p core.Project
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.HasPrefix(p.ID, "direct_") {
		writeError(w, http.StatusBadRequest, "directoryless chat records cannot be changed into project folders; use /api/direct/attach")
		return
	}
	if p.Workspace != nil {
		writeError(w, 400, "use the verified remote workspace endpoint for SSH projects")
		return
	}
	root, err := canonicalProjectRoot(p.RootPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Opening an existing folder is idempotent, including aliases and symlinks.
	// Serialize lookup + insert so rapid or concurrent clicks cannot duplicate it.
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, existing := range projects {
		if core.IsDirectorylessProject(&existing) {
			continue
		}
		if remoteProject(&existing) {
			if p.ID == existing.ID {
				writeError(w, 400, "remote project history cannot be rebound to a local directory")
				return
			}
			continue
		}
		path := existing.RootPath
		if path == "" || path == "." {
			path, _ = filepath.Abs(s.workspaceRoot)
		}
		canonical, resolveErr := canonicalProjectRoot(path)
		if p.ID == "" && resolveErr == nil && canonical == root {
			existing.RootPath = canonical
			writeJSON(w, http.StatusOK, existing)
			return
		}
		if p.ID == existing.ID && (resolveErr != nil || canonical != root) {
			writeError(w, http.StatusBadRequest, "open a different folder as a new project; existing project history stays with its folder")
			return
		}
	}
	p.RootPath = root
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		p.Name = filepath.Base(root)
	}
	if p.ID == "" {
		p.ID = core.NewID("proj")
	}
	if p.Mode == "" {
		p.Mode = core.ModeLeader
	}
	if p.LeaderEmployeeID == "" {
		p.LeaderEmployeeID = "bot_leader"
	}
	if p.DefaultEmployeeID == "" {
		p.DefaultEmployeeID = "bot_backend_senior"
	}
	if err := s.store.UpsertProject(r.Context(), &p); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

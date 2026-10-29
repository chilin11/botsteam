package api

import (
	"botsteam/internal/core"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"errors"
	"net/http"
	"path/filepath"
)

func (s *Server) mcpProject(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	project, err := s.store.GetProject(r.Context(), id)
	if id == "" || err != nil || project == nil {
		writeError(w, 404, "project not found")
		return "", false
	}
	if core.IsDirectorylessProject(project) {
		writeError(w, 400, store.ErrDirectoryRequired.Error())
		return "", false
	}
	if s.services.MCP == nil {
		writeError(w, 503, "MCP configuration unavailable")
		return "", false
	}
	root, err := filepath.Abs(project.RootPath)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		writeError(w, 400, "project workspace unavailable")
		return "", false
	}
	return root, true
}
func (s *Server) handleGetMCP(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("project_id")
	if _, ok := s.mcpProject(w, r, id); !ok {
		return
	}
	config, err := s.services.MCP.Get(id)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, config)
}
func (s *Server) handleSaveMCP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string             `json:"project_id"`
		Revision  int                `json:"revision"`
		Servers   []mcpconfig.Server `json:"servers"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, mcpconfig.MaxBytes)
	if decode(r, &req) != nil {
		writeError(w, 400, "invalid bounded MCP configuration")
		return
	}
	if _, ok := s.mcpProject(w, r, req.ProjectID); !ok {
		return
	}
	config, err := s.services.MCP.Save(req.ProjectID, req.Revision, req.Servers)
	if err != nil {
		status := 400
		if errors.Is(err, mcpconfig.ErrConflict) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 200, config)
}
func (s *Server) handleTestMCP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string `json:"project_id"`
		ServerID  string `json:"server_id"`
		Revision  int    `json:"revision"`
		Confirm   bool   `json:"confirm"`
	}
	if decode(r, &req) != nil || !req.Confirm || req.ServerID == "" {
		writeError(w, 400, "explicit confirmation and saved MCP server required")
		return
	}
	root, ok := s.mcpProject(w, r, req.ProjectID)
	if !ok {
		return
	}
	if !s.mcpProbeMu.TryLock() {
		writeError(w, 409, "another MCP connection test is still running")
		return
	}
	defer s.mcpProbeMu.Unlock()
	snapshot, _, err := s.services.MCP.Snapshot(req.ProjectID, root, req.ServerID, req.Revision)
	if err != nil {
		status := 400
		if errors.Is(err, mcpconfig.ErrConflict) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	result, err := piruntime.ProbeMCP(r.Context(), s.services.PiPath, s.services.ExtensionPath, snapshot)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

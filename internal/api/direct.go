package api

import (
	"errors"
	"net/http"
	"strings"

	"botsteam/internal/store"
)

func directError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, store.ErrDirectNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrDirectActive), errors.Is(err, store.ErrDirectConflict):
		status = http.StatusConflict
	}
	writeError(w, status, err.Error())
}

func (s *Server) handleResolveDirect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EmployeeID string `json:"employee_id"`
	}
	if decode(r, &req) != nil || strings.TrimSpace(req.EmployeeID) == "" {
		writeError(w, 400, "employee_id required")
		return
	}
	p, err := s.store.ResolveDirectorylessProject(r.Context(), req.EmployeeID)
	if err != nil {
		directError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleAttachDirect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EmployeeID string `json:"employee_id"`
		ProjectID  string `json:"project_id"`
	}
	if decode(r, &req) != nil || strings.TrimSpace(req.EmployeeID) == "" || strings.TrimSpace(req.ProjectID) == "" {
		writeError(w, 400, "employee_id and project_id required")
		return
	}
	attached, err := s.engine.AttachDirectorylessChat(r.Context(), req.EmployeeID, req.ProjectID)
	if err != nil {
		directError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, attached)
}

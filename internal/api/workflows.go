package api

import (
	"errors"
	"net/http"
	"strconv"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Saved workflows are global templates (any project may run them). Writes use
// revision CAS so a stale editor never silently replaces a newer version.

type workflowRequest struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Steps       []core.WorkflowStep `json:"steps"`
	Revision    int                 `json:"revision"`
}

func (s *Server) routeWorkflows() {
	s.mux.HandleFunc("GET /api/workflows", s.handleListWorkflows)
	s.mux.HandleFunc("POST /api/workflows", s.handleSaveWorkflow)
	s.mux.HandleFunc("PUT /api/workflows/{id}", s.handleSaveWorkflow)
	s.mux.HandleFunc("DELETE /api/workflows/{id}", s.handleDeleteWorkflow)
}

func (s *Server) handleListWorkflows(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.ListWorkflows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) handleSaveWorkflow(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	var req workflowRequest
	if decode(r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid workflow")
		return
	}
	flow := &core.Workflow{ID: r.PathValue("id"), Name: req.Name, Description: req.Description, Steps: req.Steps}
	status := http.StatusOK
	if flow.ID == "" {
		status = http.StatusCreated
	}
	if err := s.store.SaveWorkflow(r.Context(), flow, req.Revision); err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, status, flow)
}

func (s *Server) handleDeleteWorkflow(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		writeError(w, http.StatusBadRequest, "current revision required")
		return
	}
	if err := s.store.DeleteWorkflow(r.Context(), r.PathValue("id"), revision); err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeWorkflowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrWorkflowNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrWorkflowConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) memoryProjectRoutes() {
	s.mux.HandleFunc("GET /api/projects/{id}/memory-policy", s.handleMemoryPolicy)
	s.mux.HandleFunc("PUT /api/projects/{id}/memory-policy", s.handleMemoryPolicy)
	s.mux.HandleFunc("GET /api/projects/{id}/memory-core", s.handleMemoryCore)
}
func (s *Server) handleMemoryPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	var result store.MemoryPolicy
	var err error
	if r.Method == http.MethodPut {
		var req struct {
			CrossProject string `json:"cross_project"`
			Expected     *int64 `json:"expected_revision"`
		}
		if decode(r, &req) != nil || req.Expected == nil {
			writeError(w, 400, "cross_project and expected_revision required")
			return
		}
		result, err = s.store.SetProjectMemoryPolicy(r.Context(), id, req.CrossProject, *req.Expected)
		if errors.Is(err, store.ErrInvalidMemoryPolicy) {
			writeError(w, 400, err.Error())
			return
		}
	} else {
		result, err = s.store.ProjectMemoryPolicy(r.Context(), id)
	}
	writeMemoryProjectResult(w, result, err)
}
func (s *Server) handleMemoryCore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.store.ProjectCoreStatus(r.Context(), r.PathValue("id"), r.URL.Query().Get("task_id"))
	writeMemoryProjectResult(w, result, err)
}
func writeMemoryProjectResult(w http.ResponseWriter, v any, err error) {
	switch {
	case err == nil:
		writeJSON(w, 200, v)
	case errors.Is(err, store.ErrMemoryNotFound):
		writeError(w, 404, "project or task not found")
	case errors.Is(err, store.ErrMemoryConflict):
		writeJSON(w, 409, map[string]string{"code": "conflict", "reason": "revision_mismatch", "error": "memory policy revision conflict"})
	default:
		writeError(w, 503, "project memory settings unavailable")
	}
}

package api

import (
	"errors"
	"net/http"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func (s *Server) memoryProjectRoutes() {
	s.mux.HandleFunc("GET /api/projects/{id}/memory-policy", s.handleMemoryPolicy)
	s.mux.HandleFunc("PUT /api/projects/{id}/memory-policy", s.handleMemoryPolicy)
	s.mux.HandleFunc("GET /api/projects/{id}/memory-core", s.handleMemoryCore)
	s.mux.HandleFunc("GET /api/projects/{id}/employees/{employee_id}/memory-core", s.handleEmployeeMemoryCore)
	s.mux.HandleFunc("GET /api/projects/{id}/memory-employee-core", s.handleEmployeeMemoryCore)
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
			invalidMemoryRequest(w, "expected_revision", "cross_project and expected_revision required")
			return
		}
		result, err = s.store.SetProjectMemoryPolicy(r.Context(), id, req.CrossProject, *req.Expected)
		if errors.Is(err, store.ErrInvalidMemoryPolicy) {
			invalidMemoryRequest(w, "cross_project", "invalid memory policy or revision")
			return
		}
	} else {
		result, err = s.store.ProjectMemoryPolicy(r.Context(), id)
	}
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) handleMemoryCore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.store.ProjectCoreStatus(r.Context(), r.PathValue("id"), r.URL.Query().Get("task_id"))
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	// The project handbook never consumes a personal slot.
	type projectItem struct {
		store.CoreItem
		PinTier core.MemoryPinTier `json:"pin_tier"`
	}
	items := make([]projectItem, len(result.Items))
	for i, item := range result.Items {
		items[i].CoreItem = item
	}
	writeJSON(w, http.StatusOK, struct {
		store.MemoryCoreStatus
		Items []projectItem `json:"items"`
	}{result, items})
}

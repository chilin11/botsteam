package api

import (
	"net/http"
	"strings"
)

// Both management URLs use the receiving project, never the source project.
// The Store validates task ownership and reads the policy and ACKs together.
func (s *Server) handleEmployeeMemoryCore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	project, employee := r.PathValue("id"), r.PathValue("employee_id")
	if employee == "" {
		employee = q.Get("employee_id")
	}
	if strings.TrimSpace(employee) == "" || len(q["employee_id"]) > 1 || q.Has("employee_id") && q.Get("employee_id") != employee {
		invalidMemoryRequest(w, "employee_id", "a single employee_id is required")
		return
	}
	if len(q["task_id"]) > 1 || q.Has("task_id") && strings.TrimSpace(q.Get("task_id")) == "" {
		invalidMemoryRequest(w, "task_id", "invalid task_id")
		return
	}
	status, err := s.store.EmployeeCoreStatus(r.Context(), project, employee, q.Get("task_id"))
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	fresh := s.memoryFreshness(r, project)
	for i := range status.Items {
		item := &status.Items[i]
		item.Freshness = fresh(item.FreshnessInput)
	}
	writeJSON(w, http.StatusOK, status)
}

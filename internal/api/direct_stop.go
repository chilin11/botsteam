package api

import (
	"botsteam/internal/engine"
	"net/http"
)

func (s *Server) handleDirectStop(w http.ResponseWriter, r *http.Request) {
	var req engine.DirectStopRequest
	if decode(r, &req) != nil || req.ProjectID == "" || req.EmployeeID == "" {
		writeError(w, 400, "project_id and assigned_employee_id required")
		return
	}
	ids, err := s.engine.StopDirect(r.Context(), req)
	if err != nil {
		writeJSON(w, 409, map[string]any{"ok": false, "task_ids": ids, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "task_ids": ids})
}

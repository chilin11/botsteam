package api

import "net/http"

// handleRunResources reports live CPU/memory of each active local Run so the
// sidebar can show which Bot is busy and how heavy it is. Read-only; it runs a
// single ps only while at least one Run is active.
func (s *Server) handleRunResources(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeJSON(w, 200, map[string]any{"runs": []any{}})
		return
	}
	runs, err := s.engine.RunResources(r.Context())
	if err != nil {
		writeError(w, 503, "resource sampling unavailable")
		return
	}
	for i := range runs {
		if t, err := s.store.GetTask(r.Context(), runs[i].TaskID); err == nil {
			runs[i].EmployeeID = t.AssignedEmployeeID
		}
	}
	writeJSON(w, 200, map[string]any{"runs": runs})
}

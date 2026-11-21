package api

import (
	"encoding/json"
	"net/http"
)

// Authenticated workbench configuration only; runtime tokens cannot grant themselves access.
func (s *Server) handlePermissionDefault(w http.ResponseWriter, r *http.Request) {
	if s.services.Permissions == nil {
		writeError(w, http.StatusServiceUnavailable, "permission service unavailable")
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Mode string `json:"mode"`
		}
		if decode(r, &req) != nil {
			writeError(w, http.StatusBadRequest, "explicit permission mode required")
			return
		}
		if err := s.services.Permissions.SetDefaultMode(req.Mode); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		raw, _ := json.Marshal(s.services.Permissions.DefaultPolicy())
		_, _ = s.store.RecordEvent(r.Context(), "", "", "permission_default_changed", string(raw))
	}
	writeJSON(w, http.StatusOK, s.services.Permissions.DefaultPolicy())
}

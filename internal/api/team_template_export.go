package api

import (
	"encoding/json"
	"net/http"

	"botsteam/internal/store"
)

// Explicit saved-role export only. No arbitrary bytes, credentials or runtime state.
func (s *Server) handleExportTeamTemplate(w http.ResponseWriter, r *http.Request) {
	ids := r.URL.Query()["employee_id"]
	if len(ids) < 1 || len(ids) > 32 {
		writeError(w, http.StatusBadRequest, "select 1–32 saved roles")
		return
	}
	employees, err := s.store.ListEmployees(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read saved roles")
		return
	}
	template := store.TeamTemplate{Format: "botsteam.team", Version: 1, Roles: []store.TeamTemplateRole{}}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			writeError(w, http.StatusBadRequest, "duplicate role selection")
			return
		}
		seen[id] = true
		found := false
		for _, e := range employees {
			if e.ID != id {
				continue
			}
			found = true
			role := e.Role
			if role == "leader" || e.ID == "bot_leader" {
				role = "architect"
			}
			caps := e.ToolCapabilities
			if caps == nil {
				caps = []string{"files", "shell", "browser", "computer", "review", "planning"}
			}
			level := e.TaskLevel
			if level == "" {
				level = "senior"
			}
			template.Roles = append(template.Roles, store.TeamTemplateRole{Name: e.Name, Role: role, TaskLevel: level, Avatar: e.Avatar, Instructions: e.Instructions, ToolCapabilities: caps})
			break
		}
		if !found {
			writeError(w, http.StatusNotFound, "saved role no longer exists")
			return
		}
	}
	if err := store.ValidateTeamTemplate(&template); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := json.MarshalIndent(template, "", "  ")
	if err != nil || len(data) > store.TeamTemplateMaxBytes {
		writeError(w, http.StatusBadRequest, "template exceeds 256 KiB")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="botsteam-team-v1.json"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

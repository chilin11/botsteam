package api

import (
	"errors"
	"net/http"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// This is the authenticated UI's create-only endpoint. Model writes use the
// runtime bridge's task-derived owners and explicit expected revision instead.
func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID   string `json:"project_id"`
		EmployeeID  string `json:"employee_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Body        string `json:"body"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, 400, "invalid skill document")
		return
	}
	skill := &core.Skill{ProjectID: req.ProjectID, EmployeeID: req.EmployeeID, Name: req.Name, Description: req.Description, Body: req.Body, Active: true}
	if err := store.ValidateSkill(skill); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	project, err := s.store.GetProject(r.Context(), req.ProjectID)
	if err != nil {
		writeError(w, 500, "could not read skill project")
		return
	}
	if project == nil {
		writeError(w, 404, "project not found")
		return
	}
	if core.IsDirectorylessProject(project) {
		writeError(w, 400, store.ErrDirectoryRequired.Error())
		return
	}
	employee, err := s.store.GetEmployee(r.Context(), req.EmployeeID)
	if err != nil {
		writeError(w, 500, "could not read skill owner")
		return
	}
	if employee == nil {
		writeError(w, 404, "skill owner not found")
		return
	}
	if err := s.store.SaveSkill(r.Context(), skill); err != nil {
		if errors.Is(err, store.ErrSkillConflict) {
			writeError(w, 409, err.Error())
		} else {
			writeError(w, 500, "could not save skill")
		}
		return
	}
	writeJSON(w, 201, skill)
}

func (s *Server) handleSkillDetail(w http.ResponseWriter, r *http.Request) {
	projectID, employeeID := r.URL.Query().Get("project_id"), r.URL.Query().Get("employee_id")
	if projectID == "" || employeeID == "" {
		writeError(w, 400, "project_id and employee_id required")
		return
	}
	skill, err := s.store.GetManagedSkill(r.Context(), projectID, employeeID, r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid skill owner/name/id")
		return
	}
	if skill == nil {
		writeError(w, 404, "skill not found")
		return
	}
	writeJSON(w, 200, skill)
}

package api

import (
	"errors"
	"net/http"
	"strconv"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Scope fields: project_id "" = every project, employee_id "" = every Bot.
type skillRequest struct {
	ProjectID        string `json:"project_id"`
	EmployeeID       string `json:"employee_id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Body             string `json:"body"`
	Active           *bool  `json:"active,omitempty"`
	ExpectedRevision int    `json:"expected_revision,omitempty"`
}

// skillOwners checks that a named project/Bot exists; empty means "all".
func (s *Server) skillOwners(w http.ResponseWriter, r *http.Request, projectID, employeeID string) bool {
	if projectID != "" {
		project, err := s.store.GetProject(r.Context(), projectID)
		if err != nil {
			writeError(w, 500, "could not read skill project")
			return false
		}
		if project == nil {
			writeError(w, 404, "project not found")
			return false
		}
		if core.IsDirectorylessProject(project) {
			writeError(w, 400, store.ErrDirectoryRequired.Error())
			return false
		}
	}
	if employeeID != "" {
		employee, err := s.store.GetEmployee(r.Context(), employeeID)
		if err != nil {
			writeError(w, 500, "could not read skill owner")
			return false
		}
		if employee == nil {
			writeError(w, 404, "skill owner not found")
			return false
		}
	}
	return true
}

func writeSkillError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrSkillConflict):
		writeError(w, 409, err.Error())
	case errors.Is(err, store.ErrSkillNotFound):
		writeError(w, 404, err.Error())
	default:
		writeError(w, 500, "could not save skill")
	}
}

// This is the authenticated UI's create-only endpoint. Model writes use the
// runtime bridge's task-derived owners and explicit expected revision instead.
func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	var req skillRequest
	if err := decode(r, &req); err != nil {
		writeError(w, 400, "invalid skill document")
		return
	}
	skill := &core.Skill{ProjectID: req.ProjectID, EmployeeID: req.EmployeeID, Name: req.Name, Description: req.Description, Body: req.Body, Active: req.Active == nil || *req.Active}
	if err := store.ValidateSkill(skill); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !s.skillOwners(w, r, req.ProjectID, req.EmployeeID) {
		return
	}
	if err := s.store.SaveSkill(r.Context(), skill); err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, 201, skill)
}

// handleUpdateSkill edits content, scope and enabled state (CAS on revision).
func (s *Server) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	var req skillRequest
	if err := decode(r, &req); err != nil || req.ExpectedRevision <= 0 || req.Active == nil {
		writeError(w, 400, "skill document, active and expected_revision required")
		return
	}
	skill := &core.Skill{ID: r.PathValue("id"), ProjectID: req.ProjectID, EmployeeID: req.EmployeeID, Name: req.Name, Description: req.Description, Body: req.Body, Active: *req.Active, Revision: req.ExpectedRevision}
	if err := store.ValidateSkill(skill); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !s.skillOwners(w, r, req.ProjectID, req.EmployeeID) {
		return
	}
	if err := s.store.UpdateSkill(r.Context(), skill); err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, 200, skill)
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("expected_revision"))
	if err != nil || revision <= 0 {
		writeError(w, 400, "expected_revision required")
		return
	}
	if err := s.store.DeleteSkill(r.Context(), r.PathValue("id"), revision); err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleSkillDetail is the authenticated preview/editor read (inactive included).
func (s *Server) handleSkillDetail(w http.ResponseWriter, r *http.Request) {
	skill, err := s.store.GetSkillByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid skill id")
		return
	}
	if skill == nil {
		writeError(w, 404, "skill not found")
		return
	}
	writeJSON(w, 200, skill)
}

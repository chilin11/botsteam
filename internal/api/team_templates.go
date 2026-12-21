package api

import (
	"errors"
	"io"
	"net/http"

	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// registerTeamTemplateRoutes is called by Server.routes. Existing authentication
// and CSRF middleware apply to both endpoints. Neither endpoint starts runtime work.
func (s *Server) registerTeamTemplateRoutes() {
	s.mux.HandleFunc("POST /api/team-templates/preview", s.handlePreviewTeamTemplate)
	s.mux.HandleFunc("POST /api/team-templates/import", s.handleImportTeamTemplate)
	s.mux.HandleFunc("GET /api/team-templates/export", s.handleExportTeamTemplate)
}
func readTeamTemplate(w http.ResponseWriter, r *http.Request) *store.TeamTemplate {
	r.Body = http.MaxBytesReader(w, r.Body, store.TeamTemplateMaxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "template exceeds 256 KiB")
		} else {
			writeError(w, http.StatusBadRequest, "could not read template")
		}
		return nil
	}
	template, err := store.DecodeTeamTemplate(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil
	}
	return template
}
func teamTemplateError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrTeamTemplateConflict) || errors.Is(err, store.ErrTeamTemplateLeader) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "team template operation failed; refresh the roster before trying again")
}
func (s *Server) handlePreviewTeamTemplate(w http.ResponseWriter, r *http.Request) {
	template := readTeamTemplate(w, r)
	if template == nil {
		return
	}
	defaults, err := s.store.PreviewTeamTemplate(r.Context(), template, s.templateThinking())
	if err != nil {
		teamTemplateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"template": template, "defaults": defaults})
}
func (s *Server) handleImportTeamTemplate(w http.ResponseWriter, r *http.Request) {
	template := readTeamTemplate(w, r)
	if template == nil {
		return
	}
	employees, err := s.store.ImportTeamTemplate(r.Context(), template, s.templateThinking())
	if err != nil {
		teamTemplateError(w, err)
		return
	}
	// IDs identify newly created rows for reconciliation, never portable template content.
	ids := make([]string, 0, len(employees))
	for _, employee := range employees {
		ids = append(ids, employee.ID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created_ids": ids})
}

func (s *Server) templateThinking() store.TemplateThinking {
	models, _ := piruntime.ListModels(s.agentDir())
	return func(provider, id, level string) string {
		if m, ok := piruntime.ThinkingModel(models, provider, id); ok {
			return m.ResolveThinking(level)
		}
		return level
	}
}

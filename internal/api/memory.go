package api

import (
	"errors"
	"net/http"
	"strconv"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func memoryError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, store.ErrMemoryConflict) {
		status = http.StatusConflict
	}
	if errors.Is(err, store.ErrMemoryNotFound) {
		status = http.StatusNotFound
	}
	writeError(w, status, err.Error())
}

func (s *Server) handleListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.MemoryFilter{ProjectID: q.Get("project_id"), EmployeeID: q.Get("employee_id"), Scope: core.MemoryScope(q.Get("scope")), Verification: core.VerificationStatus(q.Get("verification")), Query: q.Get("q")}
	if raw := q.Get("all_projects"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, 400, "invalid all_projects")
			return
		}
		f.AllEmployeeProjects = value
	}
	// Compatibility for older owner_id clients; never ignore a conflicting project.
	if owner := q.Get("owner_id"); owner != "" {
		switch f.Scope {
		case core.ScopeProject:
			if f.ProjectID != "" && f.ProjectID != owner {
				writeError(w, 400, "conflicting project owner")
				return
			}
			f.ProjectID = owner
		case core.ScopeEmployee:
			if f.EmployeeID != "" && f.EmployeeID != owner {
				writeError(w, 400, "conflicting employee owner")
				return
			}
			f.EmployeeID = owner
		default:
			writeError(w, 400, "owner_id requires project or employee scope")
			return
		}
	}
	if f.ProjectID == "" && f.Scope == "" {
		f.Scope = core.ScopeGlobal
	}
	if raw := q.Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			writeError(w, 400, "invalid offset")
			return
		}
		f.Offset = value
	}
	f.Limit = 50
	mems, err := s.store.ListMemories(r.Context(), f)
	if err != nil {
		memoryError(w, err)
		return
	}
	rows := make([]managedMemory, 0, len(mems))
	names := map[string]string{}
	fresh := s.memoryFreshness(r, f.ProjectID)
	for _, m := range mems {
		name, seen := names[m.ProjectID]
		if !seen && m.ProjectID != "" {
			if p, _ := s.store.GetProject(r.Context(), m.ProjectID); p != nil {
				if core.IsDirectorylessProject(p) {
					name = "no-workspace"
				} else {
					name = p.Name
				}
			}
			names[m.ProjectID] = name
		}
		rows = append(rows, managedMemory{MemoryEntry: m, SourceProjectName: name, Freshness: fresh(m)})
	}
	writeJSON(w, 200, rows)
}

type managedMemory struct {
	core.MemoryEntry
	SourceProjectName string `json:"source_project_name,omitempty"`
	// Freshness is the same staleness signal Bots receive at recall (e.g. a
	// named project path no longer exists), shown so the user can fix it.
	Freshness any `json:"freshness,omitempty"`
}

// memoryFreshness checks memories against one project's current files.
func (s *Server) memoryFreshness(r *http.Request, projectID string) func(core.MemoryEntry) any {
	if s.engine == nil || projectID == "" {
		return func(core.MemoryEntry) any { return nil }
	}
	return s.engine.MemoryFreshnessCheck(r.Context(), projectID)
}

// POST /api/memories/{id}/helpful {"project_id"}: the user's "useful"
// feedback. It is a ranking tie-break only, never trust or verification.
func (s *Server) handleMemoryHelpful(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string `json:"project_id"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, 400, "invalid memory feedback")
		return
	}
	m, err := s.store.MarkMemoryHelpful(r.Context(), r.PathValue("id"), req.ProjectID)
	if err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 200, managedMemory{MemoryEntry: *m, Freshness: s.memoryFreshness(r, req.ProjectID)(*m)})
}

func (s *Server) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	// No caller-selected ID/source/revision/status: this is an explicit user-authored fact.
	var req struct {
		ProjectID        string           `json:"project_id"`
		EmployeeID       string           `json:"employee_id"`
		Scope            core.MemoryScope `json:"scope"`
		Kind             string           `json:"kind"`
		Title            string           `json:"title"`
		Content          string           `json:"content"`
		Evidence         string           `json:"evidence"`
		ReplacesID       string           `json:"replaces_id"`
		ExpectedRevision int              `json:"expected_revision"`
		Aliases          []string         `json:"aliases"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, 400, "invalid memory request")
		return
	}
	if req.Scope == "" {
		req.Scope = core.ScopeProject
	}
	m := &core.MemoryEntry{ProjectID: req.ProjectID, EmployeeID: req.EmployeeID, Scope: req.Scope, Kind: req.Kind, Title: req.Title, Content: req.Content, Evidence: req.Evidence, ReplacesID: req.ReplacesID, ExpectedRevision: req.ExpectedRevision, Aliases: req.Aliases, Source: "user", Verification: core.VerificationValidated}
	if err := s.store.SaveMemory(r.Context(), m); err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 201, m)
}

func (s *Server) handleReviewMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID    string                  `json:"project_id"`
		Revision     int                     `json:"revision"`
		Verification core.VerificationStatus `json:"verification"`
		Evidence     string                  `json:"evidence"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, 400, "invalid memory review")
		return
	}
	m, err := s.store.ReviewMemory(r.Context(), r.PathValue("id"), req.ProjectID, req.Revision, req.Verification, req.Evidence)
	if err != nil {
		memoryError(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) handleMemoryRevision(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.PathValue("revision"))
	if err != nil || revision < 1 {
		writeError(w, 400, "positive revision required")
		return
	}
	m, err := s.store.GetMemoryRevision(r.Context(), r.PathValue("id"), revision)
	if err != nil {
		memoryError(w, err)
		return
	}
	if m.ProjectID != r.URL.Query().Get("project_id") {
		writeError(w, 404, "memory not found")
		return
	}
	writeJSON(w, 200, m)
}

// Authenticated user management only, never a runtime-token endpoint.
func (s *Server) handleGetMemory(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.GetMemory(r.Context(), r.PathValue("id"))
	if err != nil {
		memoryError(w, err)
		return
	}
	if m == nil {
		writeError(w, 404, "memory not found")
		return
	}
	writeJSON(w, 200, managedMemory{MemoryEntry: *m, Freshness: s.memoryFreshness(r, r.URL.Query().Get("project_id"))(*m)})
}

package api

import (
	"net/http"
	"strconv"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func memorySummary(m core.MemoryEntry) core.MemorySummaryView {
	text, source := store.EffectiveMemorySummary(m)
	return core.MemorySummaryView{EffectiveSummary: text, SummarySource: source}
}

// A view project affects only path checks; never substitute it into the SQL filter.
func memoryViewProject(r *http.Request, fallback string) string {
	if view := r.URL.Query().Get("view_project_id"); view != "" {
		return view
	}
	return fallback
}

func (s *Server) handleListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.MemoryFilter{ProjectID: q.Get("project_id"), EmployeeID: q.Get("employee_id"), Scope: core.MemoryScope(q.Get("scope")), Verification: core.VerificationStatus(q.Get("verification")), Query: q.Get("q")}
	if raw := q.Get("all_projects"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			invalidMemoryRequest(w, "all_projects", "invalid all_projects")
			return
		}
		f.AllEmployeeProjects = value
	}
	// Compatibility for older owner_id clients; never ignore a conflicting project.
	if owner := q.Get("owner_id"); owner != "" {
		switch f.Scope {
		case core.ScopeProject:
			if f.ProjectID != "" && f.ProjectID != owner {
				invalidMemoryRequest(w, "owner_id", "conflicting project owner")
				return
			}
			f.ProjectID = owner
		case core.ScopeEmployee:
			if f.EmployeeID != "" && f.EmployeeID != owner {
				invalidMemoryRequest(w, "owner_id", "conflicting employee owner")
				return
			}
			f.EmployeeID = owner
		default:
			invalidMemoryRequest(w, "owner_id", "owner_id requires project or employee scope")
			return
		}
	}
	if f.ProjectID == "" && f.Scope == "" {
		f.Scope = core.ScopeGlobal
	}
	if raw := q.Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			invalidMemoryRequest(w, "offset", "invalid offset")
			return
		}
		f.Offset = value
	}
	if q.Has("pin_tier") {
		tier := core.MemoryPinTier(q.Get("pin_tier"))
		if len(q["pin_tier"]) != 1 || f.Scope != core.ScopeEmployee || tier != "none" && tier != core.MemoryPinSummary && tier != core.MemoryPinTitle {
			memoryWriteError(w, &store.MemoryInputError{Field: "pin_tier", Reason: "invalid_pin_tier", Message: "pin_tier requires employee scope and summary, title or none"})
			return
		}
		if tier == "none" {
			tier = core.MemoryPinNone
		}
		f.PinTier = &tier
	}
	switch f.Scope {
	case "", core.ScopeEmployee, core.ScopeGlobal, core.ScopeProject, core.ScopeTask:
	default:
		memoryWriteError(w, &store.MemoryInputError{Field: "scope", Reason: "invalid_scope", Message: "invalid memory scope"})
		return
	}
	if f.AllEmployeeProjects && (f.Scope != core.ScopeEmployee || f.EmployeeID == "" || f.ProjectID != "") {
		invalidMemoryRequest(w, "all_projects", "all_projects requires an employee owner and no project filter")
		return
	}
	if f.ProjectID == "" && f.Scope != core.ScopeGlobal && (f.Scope != core.ScopeEmployee || f.EmployeeID == "") {
		invalidMemoryRequest(w, "scope", "missing memory owner")
		return
	}
	switch f.Verification {
	case "", core.VerificationRecorded, core.VerificationValidated, core.VerificationCandidate, core.VerificationRejected, core.VerificationStale:
	default:
		invalidMemoryRequest(w, "verification", "invalid verification")
		return
	}
	if len(f.Query) > 1024 {
		invalidMemoryRequest(w, "q", "memory query exceeds 1024 bytes")
		return
	}
	f.Limit = 50
	mems, err := s.store.ListMemories(r.Context(), f)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	rows := make([]managedMemory, 0, len(mems))
	names := map[string]string{}
	fresh := s.memoryFreshness(r, memoryViewProject(r, f.ProjectID))
	for _, m := range mems {
		name, seen := names[m.ProjectID]
		if !seen && m.ProjectID != "" {
			name = s.memoryProjectName(r, m.ProjectID)
			names[m.ProjectID] = name
		}
		rows = append(rows, managedMemory{MemoryEntry: m, MemorySummaryView: memorySummary(m), SourceProjectName: name, Freshness: fresh(m)})
	}
	writeJSON(w, 200, rows)
}

func (s *Server) memoryProjectName(r *http.Request, id string) string {
	if id == "" {
		return ""
	}
	p, _ := s.store.GetProject(r.Context(), id)
	if p == nil {
		return ""
	}
	if core.IsDirectorylessProject(p) {
		return "no-workspace"
	}
	return p.Name
}

type managedMemory struct {
	core.MemorySummaryView
	core.MemoryEntry
	SourceProjectName string `json:"source_project_name,omitempty"`
	// Freshness is the same staleness signal Bots receive at recall (e.g. a
	// named project path no longer exists), shown so the user can fix it.
	Freshness any `json:"freshness,omitempty"`
}

// memoryFreshness checks memories against one project's current files.
func (s *Server) memoryFreshness(r *http.Request, projectID string) func(core.MemoryEntry) any {
	if s.engine == nil {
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
		invalidMemoryRequest(w, "", "invalid memory feedback")
		return
	}
	m, err := s.store.MarkMemoryHelpful(r.Context(), r.PathValue("id"), req.ProjectID)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	writeJSON(w, 200, managedMemory{MemoryEntry: *m, MemorySummaryView: memorySummary(*m), Freshness: s.memoryFreshness(r, req.ProjectID)(*m)})
}

func (s *Server) handleReviewMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID    string                  `json:"project_id"`
		Revision     int                     `json:"revision"`
		Verification core.VerificationStatus `json:"verification"`
		Evidence     string                  `json:"evidence"`
	}
	if err := decode(r, &req); err != nil {
		invalidMemoryRequest(w, "", "invalid memory review")
		return
	}
	m, err := s.store.ReviewMemory(r.Context(), r.PathValue("id"), req.ProjectID, req.Revision, req.Verification, req.Evidence)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	result := store.MemoryWriteResult{MemoryEntry: *m, Code: "unchanged"}
	if m.Revision != req.Revision {
		result.Code, result.Changed, result.ChangeType = "replaced", true, "verification"
		result.Previous = &store.MemoryRef{ID: m.ID, Revision: req.Revision}
	}
	writeMemoryResult(w, 200, result)
}

func (s *Server) handleMemoryRevision(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.PathValue("revision"))
	if err != nil || revision < 1 {
		invalidMemoryRequest(w, "revision", "positive revision required")
		return
	}
	m, err := s.store.GetMemoryRevision(r.Context(), r.PathValue("id"), revision)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	if m.ProjectID != r.URL.Query().Get("project_id") {
		memoryWriteError(w, store.ErrMemoryNotFound)
		return
	}
	writeJSON(w, 200, managedMemory{MemoryEntry: *m, MemorySummaryView: memorySummary(*m), SourceProjectName: s.memoryProjectName(r, m.ProjectID)})
}

// Authenticated user management only, never a runtime-token endpoint.
func (s *Server) handleGetMemory(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.GetMemory(r.Context(), r.PathValue("id"))
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	if m == nil {
		memoryWriteError(w, store.ErrMemoryNotFound)
		return
	}
	writeJSON(w, 200, managedMemory{MemoryEntry: *m, MemorySummaryView: memorySummary(*m), SourceProjectName: s.memoryProjectName(r, m.ProjectID), Freshness: s.memoryFreshness(r, memoryViewProject(r, r.URL.Query().Get("project_id")))(*m)})
}

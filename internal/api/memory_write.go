package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) memoryManagementRoutes() {
	s.mux.HandleFunc("POST /api/memories/resolve", s.handleResolveMemories)
	s.mux.HandleFunc("POST /api/memories/{id}/feedback", s.handleMemoryFeedback)
	s.mux.HandleFunc("GET /api/memories", s.handleListMemories)
	s.mux.HandleFunc("GET /api/memories/{id}", s.handleGetMemory)
	s.mux.HandleFunc("POST /api/memories", s.handleCreateMemory)
	s.mux.HandleFunc("PATCH /api/memories/{id}/metadata", s.handleMemoryMetadata)
	s.mux.HandleFunc("POST /api/memories/{id}/review", s.handleReviewMemory)
	s.mux.HandleFunc("POST /api/memories/{id}/helpful", s.handleMemoryHelpful)
	s.mux.HandleFunc("GET /api/memories/{id}/revisions/{revision}", s.handleMemoryRevision)
}

func (s *Server) handleMemoryMetadata(w http.ResponseWriter, r *http.Request) {
	var in store.MemoryMetadata
	if decode(r, &in) != nil || in.ExpectedRevision < 1 {
		writeError(w, 400, "invalid memory metadata or expected_revision")
		return
	}
	result, err := s.store.UpdateMemoryMetadata(r.Context(), r.PathValue("id"), in)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	writeJSON(w, 200, result)
}
func (s *Server) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	var in store.ManagedMemoryInput
	if decode(r, &in) != nil {
		writeError(w, 400, "invalid memory request")
		return
	}
	result, err := s.store.SaveManagedMemory(r.Context(), in)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	status := 200
	if result.Code == "created" || result.ChangeType == "content" {
		status = 201
	}
	writeJSON(w, status, result)
}
func memoryWriteError(w http.ResponseWriter, err error) {
	var conflict *store.MemoryConflict
	switch {
	case errors.Is(err, store.ErrMemoryConflict), errors.Is(err, store.ErrCoreLimit):
		if !errors.As(err, &conflict) {
			conflict = &store.MemoryConflict{Reason: "revision_mismatch"}
			if errors.Is(err, store.ErrCoreLimit) {
				conflict.Reason = "core_limit"
			}
		}
		writeJSON(w, 409, struct {
			Code  string `json:"code"`
			Error string `json:"error"`
			*store.MemoryConflict
		}{"conflict", "memory conflict: " + conflict.Reason, conflict})
	case errors.Is(err, store.ErrMemoryNotFound):
		writeError(w, 404, "memory not found")
	case errors.Is(err, store.ErrMemoryDenied):
		writeError(w, 403, "memory mutation not permitted")
	case errors.Is(err, store.ErrMemoryInput):
		writeError(w, 400, err.Error())
	default:
		writeError(w, 503, "memory write unavailable")
	}
}

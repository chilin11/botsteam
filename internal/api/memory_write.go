package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"botsteam/internal/core"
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

// The generic JSON decoder replaces invalid UTF-8 with U+FFFD. Reject it
// before decoding authored text, and distinguish empty strings from null.
func decodeMemoryEdit(r *http.Request, dst any) error {
	var raw json.RawMessage
	if decode(r, &raw) != nil {
		return store.ErrMemoryInput
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return store.ErrMemoryInput
	}
	if !utf8.Valid(fields["summary"]) {
		return &store.MemoryInputError{Reason: "summary_invalid", Field: "summary", Message: "valid UTF-8 required"}
	}
	if !utf8.Valid(raw) {
		return store.ErrMemoryInput
	}
	for _, key := range []string{"summary", "summary_confirmed", "pin_tier", "confirm"} {
		if bytes.Equal(fields[key], []byte("null")) {
			return &store.MemoryInputError{Reason: "invalid_request", Field: key, Message: "null is not a valid memory edit"}
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return store.ErrMemoryInput
	}
	return nil
}

func (s *Server) handleMemoryMetadata(w http.ResponseWriter, r *http.Request) {
	var in store.MemoryMetadata
	if err := decodeMemoryEdit(r, &in); err != nil {
		memoryWriteError(w, err)
		return
	}
	if in.ExpectedRevision < 1 {
		invalidMemoryRequest(w, "expected_revision", "positive expected_revision required")
		return
	}
	result, err := s.store.UpdateMemoryMetadata(r.Context(), r.PathValue("id"), in)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	writeMemoryResult(w, 200, result)
}
func (s *Server) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	var in store.ManagedMemoryInput
	if err := decodeMemoryEdit(r, &in); err != nil {
		memoryWriteError(w, err)
		return
	}
	switch in.Scope {
	case "", core.ScopeEmployee, core.ScopeProject, core.ScopeGlobal:
	default:
		memoryWriteError(w, &store.MemoryInputError{Reason: "invalid_scope", Field: "scope", Message: "invalid memory scope"})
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
	writeMemoryResult(w, status, result)
}

func writeMemoryResult(w http.ResponseWriter, status int, result store.MemoryWriteResult) {
	writeJSON(w, status, struct {
		store.MemoryWriteResult
		core.MemorySummaryView
	}{result, memorySummary(result.MemoryEntry)})
}

func invalidMemoryRequest(w http.ResponseWriter, field, message string) {
	memoryWriteError(w, &store.MemoryInputError{Reason: "invalid_request", Field: field, Message: message})
}

func memoryWriteError(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	var conflict *store.MemoryConflict
	var input *store.MemoryInputError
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
		writeJSON(w, 404, map[string]string{"code": "not_found", "reason": "memory_not_found", "error": "memory not found"})
	case errors.Is(err, store.ErrMemoryDenied):
		writeJSON(w, 403, map[string]string{"code": "denied", "reason": "unavailable", "error": "memory mutation not permitted"})
	case errors.As(err, &input):
		writeJSON(w, 400, struct {
			Code string `json:"code"`
			*store.MemoryInputError
		}{"invalid_input", input})
	case errors.Is(err, store.ErrMemoryInput):
		writeJSON(w, 400, map[string]string{"code": "invalid_input", "reason": "invalid_request", "error": "invalid memory request"})
	default:
		writeJSON(w, 503, map[string]string{"code": "unavailable", "reason": "memory_unavailable", "error": "memory service unavailable"})
	}
}

package api

import (
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) handleResolveMemories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		ProjectID string            `json:"project_id"`
		TaskID    string            `json:"task_id"`
		Refs      []store.MemoryRef `json:"refs"`
	}
	if decode(r, &in) != nil {
		invalidMemoryRequest(w, "refs", "invalid memory references")
		return
	}
	items, err := s.store.ResolveMemories(r.Context(), in.ProjectID, in.TaskID, in.Refs)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	// Do not enrich from live management records: the Store has already
	// applied the historical disclosure ceiling for each revision.
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) handleMemoryFeedback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in store.MemoryFeedback
	if decode(r, &in) != nil {
		invalidMemoryRequest(w, "", "invalid memory feedback")
		return
	}
	result, err := s.store.FeedbackMemory(r.Context(), r.PathValue("id"), in)
	if err != nil {
		memoryWriteError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

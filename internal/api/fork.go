package api

import (
	"errors"
	"net/http"

	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// forkRoutes is called once from Server.routes by the shared wiring owner.
func (s *Server) forkRoutes() {
	s.mux.HandleFunc("POST /api/tasks/{source_task_id}/fork", s.handleForkTask)
}

func (s *Server) handleForkTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssistantEndEventID int64  `json:"assistant_end_event_id"`
		RequestID           string `json:"request_id"`
	}
	task := r.PathValue("source_task_id")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if decode(r, &req) != nil || !store.ValidForkRequest(task, req.AssistantEndEventID, req.RequestID) {
		forkError(w, 400, "invalid_fork_request", "A source task, assistant message end event and request ID are required.")
		return
	}
	out, err := s.engine.ForkConversation(r.Context(), task, req.AssistantEndEventID, req.RequestID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, out)
	case errors.Is(err, store.ErrForkInvalid):
		forkError(w, 400, "invalid_fork_anchor", "Select an assistant reply boundary.")
	case errors.Is(err, store.ErrForkNotFound):
		forkError(w, 404, "fork_source_not_found", "The source task or reply is unavailable.")
	case errors.Is(err, store.ErrForkBusy):
		forkError(w, 409, "conversation_busy", "Wait for queued, running or maintenance work in the source chat to finish.")
	case errors.Is(err, store.ErrForkConflict):
		forkError(w, 409, "fork_request_conflict", "This request ID already targets another reply.")
	case errors.Is(err, store.ErrForkNotSingle):
		forkError(w, 422, "fork_not_single_chat", "Only a completed reply in a single-Bot chat can be branched.")
	case errors.Is(err, store.ErrForkContext):
		forkError(w, 422, "fork_context_unavailable", "The exact private model context for this reply could not be verified.")
	case errors.Is(err, engine.ErrClosed):
		forkError(w, 503, "fork_unavailable", "The chat engine is not available.")
	default:
		forkError(w, 500, "fork_failed", "The branch could not be saved.")
	}
}

func forkError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

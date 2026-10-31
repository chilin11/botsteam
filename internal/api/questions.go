package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"botsteam/internal/engine"
	"botsteam/internal/permissions"
)

func (s *Server) questionRoutes() {
	s.mux.HandleFunc("GET /api/questions", func(w http.ResponseWriter, r *http.Request) {
		projectID := r.URL.Query().Get("project_id")
		if projectID == "" {
			writeError(w, 400, "project_id required")
			return
		}
		if s.engine == nil {
			writeError(w, 503, "question service unavailable")
			return
		}
		writeJSON(w, 200, s.engine.PendingQuestions(projectID))
	})
	s.mux.HandleFunc("POST /api/questions/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TaskID string `json:"task_id"`
			RunID  string `json:"run_id"`
			engine.QuestionAnswer
		}
		if decode(r, &req) != nil || req.TaskID == "" || req.RunID == "" {
			writeError(w, 400, "observed task, Run and one explicit answer required")
			return
		}
		if s.engine == nil {
			writeError(w, 503, "question service unavailable")
			return
		}
		question, err := s.engine.ResolveQuestion(r.Context(), r.PathValue("id"), req.TaskID, req.RunID, req.QuestionAnswer)
		if err != nil {
			status := 400
			if errors.Is(err, engine.ErrQuestionInactive) {
				status = 409
			}
			writeError(w, status, err.Error())
			return
		}
		writeJSON(w, 200, question)
	})
}

// Both create and bounded polling use the same registered tool name so SSH
// forwarding retains its existing Run/tool allowlist and authentication boundary.
func (s *Server) serveAskUser(ctx context.Context, w http.ResponseWriter, run permissions.Run, callID string, args json.RawMessage) {
	var req struct {
		engine.QuestionInput
		RequestID string `json:"request_id,omitempty"`
		Abandon   bool   `json:"abandon,omitempty"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(args)))
	decoder.DisallowUnknownFields()
	if callID == "" || len(args) > 32*1024 || decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "valid question tool request required")
		return
	}
	var question *engine.UserQuestion
	var err error
	if req.RequestID != "" {
		if req.Question != "" || len(req.Options) != 0 {
			writeError(w, 400, "polling must not replace a question")
			return
		}
		if req.Abandon {
			question, err = s.engine.AbandonQuestion(ctx, run.TaskID, run.RunID, callID, req.RequestID)
		} else {
			question, err = s.engine.PollQuestion(ctx, run.TaskID, run.RunID, callID, req.RequestID)
		}
	} else {
		if req.Abandon {
			writeError(w, 400, "question identity required for abandonment")
			return
		}
		question, err = s.engine.CreateQuestion(ctx, run.TaskID, run.RunID, callID, req.QuestionInput)
	}
	if err != nil {
		status := 400
		if errors.Is(err, engine.ErrQuestionInactive) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 200, question)
}

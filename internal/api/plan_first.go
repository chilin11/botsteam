package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

type planRemoteKey struct{}

func (s *Server) planRoutes() {
	s.mux.HandleFunc("GET /api/tasks/{id}/plan", s.getPlan)
	s.mux.HandleFunc("POST /api/tasks/{id}/plan/decision", s.decidePlan)
	s.mux.HandleFunc("GET /api/tasks/{id}/plan/decision/{request_id}", s.planReceipt)
	s.mux.HandleFunc("GET /api/tasks/{id}/phase-timings", s.getTimings)
}
func planError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code, "error": code})
}
func (s *Server) getPlan(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.Drafts(r.Context(), r.PathValue("id"))
	if err != nil {
		planError(w, 500, "plan_read_failed")
		return
	}
	if len(rows) == 0 {
		planError(w, 404, "plan_not_found")
		return
	}
	actions := []string{}
	if rows[0].State == "awaiting_confirmation" {
		actions = []string{"approve", "revise", "cancel"}
	}
	writeJSON(w, 200, struct {
		store.Draft
		History []store.Draft `json:"history"`
		Actions []string      `json:"allowed_actions"`
	}{rows[0], rows[1:], actions})
}
func (s *Server) planReceipt(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.PlanResponse(r.Context(), r.PathValue("id"), r.PathValue("request_id"), "")
	if err != nil {
		planError(w, 500, "plan_read_failed")
		return
	}
	if out == nil {
		planError(w, 404, "plan_decision_not_found")
		return
	}
	writeJSON(w, 200, out)
}
func (s *Server) decidePlan(w http.ResponseWriter, r *http.Request) {
	if paired, remote := r.Context().Value(planRemoteKey{}).(bool); remote {
		if !paired {
			planError(w, 403, "csrf_required")
			return
		}
	} else if auth := r.Header.Get("Authorization"); auth != "" && !equal(auth, "Bearer "+s.security.token) || !equal(r.Header.Get("X-Botsteam-CSRF"), s.security.csrf) {
		planError(w, 403, "csrf_required")
		return
	}
	var x store.PlanDecision
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128*1024))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || !utf8.Valid(raw) || checkArgumentJSON(raw, true) != nil || dec.Decode(&x) != nil {
		planError(w, 400, "invalid_plan_decision")
		return
	}
	out, err := s.engine.DecidePlan(r.Context(), r.PathValue("id"), x)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrPlanInvalid):
			planError(w, 400, err.Error())
		case errors.Is(err, store.ErrPlanRevision), errors.Is(err, store.ErrPlanConflict), errors.Is(err, store.ErrPlanStale), errors.Is(err, store.ErrPlanReadonly):
			planError(w, 409, err.Error())
		case errors.Is(err, engine.ErrProjectStopping), errors.Is(err, engine.ErrClosed):
			planError(w, 409, "plan_busy")
		default:
			planError(w, 500, "plan_status_unknown")
		}
		return
	}
	writeJSON(w, 200, out)
}
func applyPlanState(t *core.Task, state string) {
	if state != "" {
		t.PlanFirst = true
		t.PlanState = state
		if state == "awaiting_confirmation" {
			t.Phase = state
		}
	}
}
func (s *Server) getTimings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p := r.URL.Query().Get("project_id")
	root, err := s.store.GetTask(r.Context(), id)
	if err != nil || root == nil || root.ParentID != "" || p != "" && root.ProjectID != p {
		writeError(w, 404, "task not found")
		return
	}
	now := time.Now().UTC()
	items, err := s.engine.PhaseTimings(r.Context(), id, now)
	if err != nil {
		writeError(w, 500, "phase timings unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"root_task_id": id, "as_of": now, "items": items})
}
func allowPlanningRequest(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/runtime/planning-ready", "/api/runtime/release", "/api/runtime/model-observation":
		return true
	case "/api/runtime/authorize", "/api/runtime/file", "/api/runtime/ssh-tool", "/api/runtime/tool", "/api/runtime/validate-tool-arguments":
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, requestBodyLimit(r)))
		var envelope struct {
			Name string `json:"name"`
			Tool string `json:"tool"`
		}
		if err != nil || checkArgumentJSON(raw, true) != nil || json.Unmarshal(raw, &envelope) != nil {
			return false
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if strings.HasSuffix(r.URL.Path, "/authorize") {
			return envelope.Tool == "read" || envelope.Tool == "ls" || envelope.Tool == "find" || envelope.Tool == "grep"
		}
		return engine.PlanningTool(envelope.Name)
	}
	return false
}

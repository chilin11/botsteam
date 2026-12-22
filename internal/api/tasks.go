package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	query, paged := taskListQuery(r.URL.RawQuery)
	projectID := query.Get("project_id")
	if projectID == "" {
		projectID = "proj_botsteam"
	}
	if paged {
		s.handleTaskPage(w, r, projectID, query)
		return
	}
	tasks, err := s.store.ListConversationTasks(r.Context(), projectID, query.Get("conversation_id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.listTaskViews(r.Context(), projectID, tasks); err != nil {
		writeError(w, 500, "could not read task execution state")
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleSubmitTask(w http.ResponseWriter, r *http.Request) {
	var req engine.SubmitTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	task, err := s.engine.SubmitTask(r.Context(), req)
	if err != nil && req.PlanFirst && strings.HasPrefix(err.Error(), "plan_first_") {
		code := 400
		if errors.Is(err, store.ErrPlanACP) || errors.Is(err, store.ErrPlanReadonly) {
			code = 409
		}
		planError(w, code, err.Error())
		return
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrExecutionBroker) || errors.Is(err, store.ErrIsolationACP) || errors.Is(err, store.ErrIsolationRemote) || errors.Is(err, store.ErrExecutionSelection) || errors.Is(err, store.ErrExecutionClosed) {
			writeJSON(w, 409, map[string]string{"error": err.Error(), "code": err.Error(), "reason": err.Error()})
			return
		}
		if errors.Is(err, engine.ErrContextBusy) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.store.GetTask(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if task == nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err := s.taskView(r.Context(), task); err != nil {
		writeError(w, 500, "could not read task execution state")
		return
	}
	if task.ParentID != "" && r.URL.Query().Get("include_phase_timings") == "true" {
		items, err := s.engine.PhaseTimings(r.Context(), task.ParentID, time.Now().UTC())
		if err != nil {
			writeError(w, 500, "phase timings unavailable")
			return
		}
		for _, item := range items {
			if item.ID == task.ID {
				writeJSON(w, 200, struct {
					*core.Task
					Timing engine.MemberTiming `json:"phase_timings"`
				}{task, item})
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, task)
}

// handleTurnChanges summarizes durable child deliveries for one Leader turn.
func (s *Server) handleTurnChanges(w http.ResponseWriter, r *http.Request) {
	task, err := s.store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if task == nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	changes, err := s.store.TurnChanges(r.Context(), task.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": task.ID, "project_id": task.ProjectID, "members": changes})
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	var req engine.InterruptRequest
	// Older clients posted an empty body or project_id only.
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, 400, "invalid cancellation request")
			return
		}
	}
	task, err := s.engine.InterruptTask(r.Context(), r.PathValue("id"), req)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if err := s.taskView(r.Context(), task); err != nil {
		writeError(w, 500, "could not read task execution state")
		return
	}
	writeJSON(w, 200, task)
}
func (s *Server) handleRetryTask(w http.ResponseWriter, r *http.Request) {
	var req engine.RetryRequest
	if decode(r, &req) != nil {
		writeError(w, 400, "invalid continuation request")
		return
	}
	task, err := s.engine.RetryTask(r.Context(), r.PathValue("id"), req)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 201, task)
}
func (s *Server) taskView(ctx context.Context, task *core.Task) error {
	s.engine.TaskView(task)
	if task.ParentID == "" && task.Mode == core.ModeLeader {
		states, err := s.store.ProjectPlans(ctx, task.ProjectID)
		if err != nil {
			return err
		}
		applyPlanState(task, states[task.ID])
	}
	if s.services.Permissions != nil {
		for _, approval := range s.services.Permissions.List(task.ProjectID) {
			if approval.TaskID == task.ID && approval.Status == "pending" {
				task.Phase = "waiting_approval"
				break
			}
		}
	}
	phase, err := s.store.TaskCleanupPhase(ctx, task.ID)
	if err != nil {
		return err
	}
	if phase != "" {
		task.Phase = phase
	}
	return nil
}

func (s *Server) handleDelegateSubtask(w http.ResponseWriter, r *http.Request) {
	parentID := r.PathValue("id")
	var req engine.SingleAssignment
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AssignedEmployeeID == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "assigned_employee_id and title are required")
		return
	}

	subtask, err := s.engine.AssignSubtask(r.Context(), parentID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, subtask)
}
func (s *Server) handleGetTaskStats(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	stats, err := s.engine.GetTaskSessionStats(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleCompactTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Instructions string `json:"instructions"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	res, err := s.engine.CompactTask(r.Context(), id, req.Instructions)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, engine.ErrContextBusy), errors.Is(err, engine.ErrClosed), errors.Is(err, engine.ErrProjectStopping):
			status = http.StatusConflict
		case errors.Is(err, engine.ErrContextUnavailable):
			status = http.StatusNotFound
		case errors.Is(err, engine.ErrContextUnsupported):
			status = http.StatusNotImplemented
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleTeamStopAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID      string `json:"project_id"`
		ConversationID string `json:"conversation_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.ProjectID == "" {
		req.ProjectID = "proj_botsteam"
	}
	var wips []core.HandoffContract
	var err error
	if req.ConversationID != "" {
		wips, err = s.engine.StopConversation(r.Context(), req.ProjectID, req.ConversationID)
	} else {
		wips, err = s.engine.StopAllTasks(r.Context(), req.ProjectID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped_count": len(wips), "wips": wips})
}

func (s *Server) handleTeamPivot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string `json:"project_id"`
		NewGoal   string `json:"new_goal"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.NewGoal == "" {
		writeError(w, http.StatusBadRequest, "new_goal is required")
		return
	}
	if req.ProjectID == "" {
		req.ProjectID = "proj_botsteam"
	}
	task, err := s.engine.PivotWorkflow(r.Context(), req.ProjectID, req.NewGoal)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

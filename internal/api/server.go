package api

import (
	"botsteam/internal/browserhost"
	"botsteam/internal/piruntime"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Server handles HTTP API, SSE streaming, and embedded frontend delivery.
type Server struct {
	store         *store.Store
	engine        *engine.Engine
	webFS         fs.FS
	workspaceRoot string
	mux           *http.ServeMux
	security      *securityState
	services      Services
	projectMu     sync.Mutex
	mcpProbeMu    sync.Mutex
}

// NewServer configures HTTP routing using standard library http.NewServeMux.
func NewServer(s *store.Store, eng *engine.Engine, webFS fs.FS, workspaceRoot ...string) *Server {
	root := "."
	if len(workspaceRoot) > 0 && workspaceRoot[0] != "" {
		root = workspaceRoot[0]
	}
	srv := &Server{
		store:         s,
		engine:        eng,
		webFS:         webFS,
		workspaceRoot: root,
		mux:           http.NewServeMux(),
	}
	srv.security = newSecurityState()
	srv.services.Browser = browserhost.NewFromEnv()
	srv.routes()
	srv.extraRoutes()
	srv.remoteRoutes()
	srv.workbenchRoutes()
	srv.browserRoutes()
	srv.credentialRoutes()
	srv.questionRoutes()
	srv.remoteAccessRoutes()
	return srv
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serveSecure(w, r)
}

func (s *Server) routes() {
	// Health check
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "time": time.Now().UTC()})
	})
	s.mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		runs, jobs, cleanup := s.engine.RuntimeActivity()
		writeJSON(w, http.StatusOK, map[string]any{
			"active_runs":          s.engine.ActiveCount(),
			"live_runs":            runs,
			"live_jobs":            jobs,
			"cleanup_pending_runs": cleanup,
			"max_concurrency":      s.engine.ConcurrencyLimit(),
		})
	})
	// Projects
	s.mux.HandleFunc("GET /api/projects", s.handleListProjects)
	s.mux.HandleFunc("POST /api/projects", s.handleUpsertProject)
	s.mux.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	s.mux.HandleFunc("POST /api/direct", s.handleResolveDirect)
	s.mux.HandleFunc("POST /api/direct/attach", s.handleAttachDirect)

	// Employees (Bots)
	s.mux.HandleFunc("GET /api/employees", s.handleListEmployees)
	s.mux.HandleFunc("POST /api/employees", s.handleCreateEmployee)
	s.mux.HandleFunc("PUT /api/employees/{id}", s.handleUpdateEmployee)
	s.mux.HandleFunc("POST /api/employees/{id}", s.handleUpdateEmployee)
	s.mux.HandleFunc("DELETE /api/employees/{id}", s.handleDeleteEmployee)
	s.mux.HandleFunc("GET /api/models", s.handleGetModels)
	s.mux.HandleFunc("GET /api/models/service-tier", s.handleServiceTierCapability)
	// Provider and Model Management (like PI-Desktop)
	s.mux.HandleFunc("GET /api/providers", s.handleListProviders)
	s.mux.HandleFunc("POST /api/providers", s.handleSaveProvider)
	s.mux.HandleFunc("DELETE /api/providers/{id}", s.handleDeleteProvider)
	s.mux.HandleFunc("POST /api/providers/test", s.handleTestProvider)
	// Tasks
	s.routeWorkflows()
	s.routeLoopJobs()
	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/tasks", s.handleSubmitTask)
	s.mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	s.mux.HandleFunc("GET /api/tasks/{id}/changes", s.handleTurnChanges)
	s.mux.HandleFunc("GET /api/tasks/{id}/usage", s.handleTurnUsage)
	s.mux.HandleFunc("GET /api/resources", s.handleRunResources)
	s.mux.HandleFunc("GET /api/conversations", s.handleListConversations)
	s.mux.HandleFunc("POST /api/conversations", s.handleCreateConversation)
	s.mux.HandleFunc("POST /api/conversations/{id}", s.handleUpdateConversation)
	s.mux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/retry", s.handleRetryTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/delegate", s.handleDelegateSubtask)
	s.mux.HandleFunc("GET /api/tasks/{id}/stats", s.handleGetTaskStats)
	s.mux.HandleFunc("POST /api/tasks/{id}/compact", s.handleCompactTask)
	// Team Interruption & Pivot Workflows
	s.mux.HandleFunc("POST /api/team/stop", s.handleTeamStopAll)
	s.mux.HandleFunc("POST /api/team/pivot", s.handleTeamPivot)
	s.mux.HandleFunc("GET /api/memories", s.handleListMemories)
	s.mux.HandleFunc("POST /api/memories", s.handleCreateMemory)
	s.mux.HandleFunc("POST /api/memories/{id}/review", s.handleReviewMemory)
	s.mux.HandleFunc("GET /api/memories/{id}/revisions/{revision}", s.handleMemoryRevision)
	s.mux.HandleFunc("GET /api/events", s.handleSSEEvents)

	// Workspace File Operations
	s.mux.HandleFunc("GET /api/files", s.handleListFiles)
	s.mux.HandleFunc("GET /api/file", s.handleReadFile)
	s.mux.HandleFunc("GET /api/files/download", s.handleRemoteDownload)
	s.mux.HandleFunc("POST /api/file", s.handleSaveFile)
	s.mux.HandleFunc("GET /api/diff", s.handleFileDiff)

	// Embedded Static Frontend
	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		s.mux.Handle("/", fileServer)
	}
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := make([]core.Project, 0, len(projects))
	for _, p := range projects {
		if !core.IsDirectorylessProject(&p) {
			visible = append(visible, p)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleListEmployees(w http.ResponseWriter, r *http.Request) {
	employees, err := s.store.ListEmployees(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		projectID = "proj_botsteam"
	}
	project, _ := s.store.GetProject(r.Context(), projectID)
	for i := range employees {
		if resolved, _ := s.engine.ResolveEmployeeModel(r.Context(), project, &employees[i]); resolved != nil {
			employees[i] = *resolved
		}
	}
	writeJSON(w, http.StatusOK, employees)
}

func (s *Server) handleUpdateEmployee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var req core.Employee
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &req) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if rawTier, present := fields["service_tier"]; present {
		if err := serviceTierField(rawTier); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	if err := core.ValidateToolCapabilities(req.ToolCapabilities); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := s.store.GetEmployee(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load role configuration")
		return
	}
	if existing != nil {
		if req.Name != "" {
			existing.Name = req.Name
		}
		if req.Role != "" {
			existing.Role = req.Role
		}
		if req.Avatar != "" {
			existing.Avatar = req.Avatar
		}
		if req.TaskLevel != "" {
			existing.TaskLevel = req.TaskLevel
		}
		if req.ProviderID != "" {
			existing.ProviderID = req.ProviderID
		}
		if req.ModelID != "" {
			existing.ModelID = req.ModelID
		}
		if req.ThinkingLevel != "" {
			existing.ThinkingLevel = req.ThinkingLevel
		}
		if _, present := fields["service_tier"]; present {
			existing.ServiceTier = req.ServiceTier
		}
		if _, present := fields["instructions"]; present {
			existing.Instructions = req.Instructions
		}
		if _, present := fields["tool_capabilities"]; present {
			existing.ToolCapabilities = req.ToolCapabilities
		}
		if _, present := fields["auto_compact"]; present {
			existing.AutoCompact = req.AutoCompact
		}
		if req.CompactThreshold > 0 {
			existing.CompactThreshold = req.CompactThreshold
		}
		_, tierPresent := fields["service_tier"]
		if err := s.validateEmployeeServiceTierUpdate(r.Context(), existing, tierPresent || req.ProviderID != "" || req.ModelID != ""); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if err := s.store.UpsertEmployee(r.Context(), existing); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, existing)
		return
	}
	req.ID = id
	if req.Avatar == "" {
		req.Avatar = "🤖"
	}
	if req.CompactThreshold <= 0 {
		req.CompactThreshold = 75
	}
	if err := s.validateEmployeeServiceTier(r.Context(), &req); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err := s.store.UpsertEmployee(r.Context(), &req); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, req)
}
func (s *Server) handleDeleteEmployee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "employee ID required")
		return
	}
	if err := s.store.DeleteEmployee(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCreateEmployee(w http.ResponseWriter, r *http.Request) {
	var emp core.Employee
	var raw json.RawMessage
	var fields map[string]json.RawMessage
	if json.NewDecoder(r.Body).Decode(&raw) != nil || json.Unmarshal(raw, &emp) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		writeError(w, 400, "invalid request body")
		return
	}
	// Creation has no previous value to keep, so an empty string means auto.
	if rawTier, present := fields["service_tier"]; present && string(rawTier) != `""` {
		if err := serviceTierField(rawTier); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	if err := core.ValidateToolCapabilities(emp.ToolCapabilities); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if emp.ID == "" {
		emp.ID = core.NewID("bot")
	}
	if _, present := fields["service_tier"]; !present {
		previous, err := s.store.GetEmployee(r.Context(), emp.ID)
		if err != nil {
			writeError(w, 500, "could not load Bot preference")
			return
		}
		if previous != nil {
			emp.ServiceTier = previous.ServiceTier
		}
	}
	if emp.Avatar == "" {
		emp.Avatar = "🤖"
	}
	if emp.Name == "" {
		emp.Name = "新工程师"
	}
	if emp.Role == "" {
		emp.Role = "backend"
	}
	if emp.CompactThreshold <= 0 {
		emp.CompactThreshold = 75
	}
	if err := s.validateEmployeeServiceTier(r.Context(), &emp); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err := s.store.UpsertEmployee(r.Context(), &emp); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, emp)
}

func (s *Server) handleGetModels(w http.ResponseWriter, r *http.Request) {
	models, err := piruntime.ListModels(s.agentDir())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"models": []piruntime.ModelInfo{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}
func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		projectID = "proj_botsteam"
	}
	tasks, err := s.store.ListTasksByProject(r.Context(), projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range tasks {
		if err := s.taskView(r.Context(), &tasks[i]); err != nil {
			writeError(w, 500, "could not read task execution state")
			return
		}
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
	if err != nil {
		status := http.StatusBadRequest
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
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		writeError(w, http.StatusBadRequest, "project_id required")
		return
	}
	list, err := s.store.ListConversations(r.Context(), projectID, r.URL.Query().Get("archived") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string `json:"project_id"`
		Title     string `json:"title"`
	}
	if decode(r, &req) != nil || req.ProjectID == "" {
		writeError(w, http.StatusBadRequest, "project_id required")
		return
	}
	c, err := s.store.CreateConversation(r.Context(), req.ProjectID, req.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string  `json:"project_id"`
		Title     *string `json:"title"`
		Archived  *bool   `json:"archived"`
	}
	if decode(r, &req) != nil || req.ProjectID == "" || (req.Title == nil && req.Archived == nil) {
		writeError(w, http.StatusBadRequest, "project_id and title or archived required")
		return
	}
	c, err := s.store.UpdateConversation(r.Context(), r.PathValue("id"), req.ProjectID, req.Title, req.Archived)
	if errors.Is(err, store.ErrConversationNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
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
	var req struct {
		AssignedEmployeeID string                `json:"assigned_employee_id"`
		Title              string                `json:"title"`
		Description        string                `json:"description"`
		Handoff            *core.HandoffContract `json:"handoff,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AssignedEmployeeID == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "assigned_employee_id and title are required")
		return
	}

	subtask, err := s.engine.DelegateSubtask(r.Context(), parentID, req.AssignedEmployeeID, req.Title, req.Description, req.Handoff)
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

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Runtime helpers and project-scoped files/events live in separate files.

type providerView struct {
	ID         string                `json:"id"`
	API        string                `json:"api"`
	BaseURL    string                `json:"baseUrl"`
	APIKey     string                `json:"apiKey"`
	Models     []piruntime.ModelSpec `json:"models"`
	AuthHeader *bool                 `json:"authHeader,omitempty"`
}

func (s *Server) agentDir() string {
	if s.engine != nil && s.engine.AgentDir() != "" {
		return s.engine.AgentDir()
	}
	if s.services.DataDir != "" {
		return filepath.Join(s.services.DataDir, "agent")
	}
	return ".botsteam/agent"
}

func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	mf, err := piruntime.ReadModelsFile(s.agentDir())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	piruntime.ApplyCatalogDefaults(&mf)
	views := make([]providerView, 0, len(mf.Providers))
	for id, p := range mf.Providers {
		maskedKey := ""
		if p.APIKey != "" {
			maskedKey = "••••••••"
		}
		views = append(views, providerView{
			ID:         id,
			API:        p.API,
			BaseURL:    p.BaseURL,
			APIKey:     maskedKey,
			Models:     p.Models,
			AuthHeader: p.AuthHeader,
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) handleSaveProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string                `json:"id"`
		API        string                `json:"api"`
		BaseURL    string                `json:"baseUrl"`
		APIKey     string                `json:"apiKey"`
		Models     []piruntime.ModelSpec `json:"models"`
		AuthHeader *bool                 `json:"authHeader"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeError(w, http.StatusBadRequest, "provider id required")
		return
	}
	if err := piruntime.ValidateModelSpecs(req.Models); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	existing, found := mf.Providers[id]
	if found && existing.APIKey != "" && req.APIKey == "" && ((req.API != "" && req.API != existing.API) || (req.BaseURL != "" && strings.TrimRight(req.BaseURL, "/") != strings.TrimRight(existing.BaseURL, "/"))) {
		writeError(w, 400, "endpoint or protocol changed; re-enter the API key before saving")
		return
	}
	if strings.Contains(req.APIKey, "•") {
		writeError(w, 400, "masked API keys cannot be saved")
		return
	}
	if !found {
		apiType := req.API
		if apiType == "" {
			apiType = "openai-completions"
		}
		existing = piruntime.ProviderConfig{
			API: apiType, BaseURL: req.BaseURL, APIKey: req.APIKey, Models: req.Models, AuthHeader: req.AuthHeader,
		}
	} else {
		if req.API != "" {
			existing.API = req.API
		}
		if req.BaseURL != "" {
			existing.BaseURL = req.BaseURL
		}
		if req.APIKey != "" {
			existing.APIKey = req.APIKey
		}
		if req.AuthHeader != nil {
			existing.AuthHeader = req.AuthHeader
		}
		if req.Models != nil {
			existing.Models = req.Models
		}
	}
	mf.Providers[id] = existing
	if err := piruntime.WriteModelsFile(dir, mf); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id required")
		return
	}
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	delete(mf.Providers, id)
	if err := piruntime.WriteModelsFile(dir, mf); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleTestProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string `json:"id"`
		API        string `json:"api"`
		BaseURL    string `json:"baseUrl"`
		APIKey     string `json:"apiKey"`
		AuthHeader *bool  `json:"authHeader"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "baseUrl required")
		return
	}
	// Never send a masked key. A blank editor field reuses the saved key only
	// for the same endpoint; changing hosts must not leak stored credentials.
	if req.API == "" {
		req.API = "openai-completions"
	}
	if strings.Contains(req.APIKey, "•") {
		writeError(w, 400, "masked API keys cannot be sent")
		return
	}
	if req.ID != "" {
		mf, err := piruntime.ReadModelsFile(s.agentDir())
		if err != nil {
			writeError(w, 500, "read provider configuration failed")
			return
		}
		if saved, ok := mf.Providers[req.ID]; ok && strings.TrimRight(saved.BaseURL, "/") == strings.TrimRight(req.BaseURL, "/") && saved.API == req.API {
			if req.APIKey == "" {
				req.APIKey = saved.APIKey
			}
			if req.AuthHeader == nil {
				req.AuthHeader = saved.AuthHeader
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	models, err := piruntime.ProbeModelsWithAuth(ctx, req.API, req.BaseURL, req.APIKey, req.AuthHeader != nil && *req.AuthHeader)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Model discovery failed: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"models": models,
	})
}

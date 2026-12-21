package api

import (
	"botsteam/internal/browserhost"
	"botsteam/internal/modelcatalog"
	"botsteam/internal/piruntime"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Server handles HTTP API, SSE streaming, and embedded frontend delivery.
type Server struct {
	nativeRename          func(int, string, int, string, bool) error
	store                 *store.Store
	engine                *engine.Engine
	webFS                 fs.FS
	workspaceRoot         string
	mux                   *http.ServeMux
	security              *securityState
	services              Services
	projectMu             sync.Mutex
	worktreeOnce          sync.Once
	worktreeMu            sync.Mutex
	publications          ProjectPublicationGate
	workspaceGate         workspaceGate
	employeeMu            sync.Mutex // serialize partial profile updates across both upsert routes
	mcpProbeMu            sync.Mutex
	imageMu               sync.Mutex
	turnPatchMu           sync.Mutex // bounds and orders private file-operation receipts
	notificationActionsMu sync.Mutex // order complete L1 snapshots, GC and receipt writes
	notificationPresence  notificationPresence
	webSearchMu           sync.Mutex
	webSearchHTTP         *http.Client // optional isolated transport for fixtures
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
	srv.services.Browser = browserhost.New("") // unconfigured until ConfigureServices; main consumed the host token
	srv.routes()
	srv.extraRoutes()
	srv.remoteRoutes()
	srv.workbenchRoutes()
	srv.browserRoutes()
	srv.credentialRoutes()
	srv.questionRoutes()
	srv.remoteAccessRoutes()
	srv.mux.HandleFunc("GET /api/computer-use/permissions", srv.computerPermissions)
	srv.mux.HandleFunc("POST /api/computer-use/permissions", srv.computerPermissions)
	srv.imageGenerationRoutes()
	srv.webSearchRoutes()
	srv.RegisterCommandJobRoutes()
	srv.forkRoutes()
	srv.RegisterProjectRelinkRoutes(srv.productionRelinkDeps())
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
		pending := map[string]bool{}
		if s.services.Permissions != nil {
			pending = s.services.Permissions.PendingRuns()
		}
		ids, activity := s.engine.LiveProjectActivity(pending)
		sched := s.engine.SchedulerStats()
		writeJSON(w, http.StatusOK, map[string]any{
			"app_version":           s.services.AppVersion,
			"app_build":             s.services.AppBuild,
			"active_runs":           s.engine.ActiveCount(),
			"live_runs":             runs,
			"live_jobs":             jobs,
			"cleanup_pending_runs":  cleanup,
			"live_project_ids":      ids,
			"live_project_activity": activity,
			"max_concurrency":       sched.Limit,
			"scheduler":             sched,
			"performance":           performanceProjection(s.engine.PerformanceSnapshot()),
			"acp_ssh_mcp":           s.acpSSHReady(r.Context()),
		})
	})
	// Projects
	s.mux.HandleFunc("GET /api/projects", s.handleListProjects)
	s.mux.HandleFunc("POST /api/projects", s.handleUpsertProject)
	s.mux.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	s.mux.HandleFunc("GET /api/local/directories", s.handleLocalDirectories)
	s.mux.HandleFunc("POST /api/local/directories/create", s.handleCreateLocalDirectory)
	s.mux.HandleFunc("POST /api/direct", s.handleResolveDirect)
	s.mux.HandleFunc("POST /api/direct/attach", s.handleAttachDirect)

	// Employees (Bots)
	s.mux.HandleFunc("GET /api/employees", s.handleListEmployees)
	s.mux.HandleFunc("POST /api/employees", s.handleUpsertEmployee)
	s.mux.HandleFunc("PUT /api/employees/{id}", s.handleUpsertEmployee)
	s.mux.HandleFunc("POST /api/employees/{id}", s.handleUpsertEmployee)
	s.mux.HandleFunc("DELETE /api/employees/{id}", s.handleDeleteEmployee)
	s.registerTeamTemplateRoutes()
	s.registerAttachmentRoutes()
	s.registerTaskNotificationRoutes()
	s.registerNotificationRoutes()
	s.mux.HandleFunc("GET /api/models", s.handleGetModels)
	s.registerSubscriptionRoutes() // provider_subscriptions.go; Provider management like PI-Desktop
	s.registerAntigravityRoutes()  // antigravity.go; official agy over ACP
	s.registerACPLoginActions()
	s.mux.HandleFunc("GET /api/providers", s.handleListProviders)
	s.mux.HandleFunc("POST /api/providers", s.guardSubscriptionProviderID(s.handleSaveProvider))
	s.mux.HandleFunc("DELETE /api/providers/{id}", s.handleDeleteProvider)
	s.mux.HandleFunc("POST /api/providers/test", s.handleTestProvider)
	// Tasks
	s.routeWorkflows()
	s.routeLoopJobs()
	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/tasks", s.handleSubmitTask)
	s.mux.HandleFunc("PUT /api/skills/{id}", s.handleUpdateSkill)
	s.mux.HandleFunc("DELETE /api/skills/{id}", s.handleDeleteSkill)
	s.planRoutes()
	s.mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	s.mux.HandleFunc("GET /api/tasks/{id}/changes", s.handleTurnChanges)
	s.mux.HandleFunc("GET /api/tasks/{id}/review", s.handleTurnReview)
	s.registerRestoreRoutes()
	s.mux.HandleFunc("GET /api/tasks/{id}/review/file", s.handleTurnReviewFile)
	s.mux.HandleFunc("GET /api/tasks/{id}/evidence", s.handleTurnEvidence)
	s.mux.HandleFunc("GET /api/tasks/{id}/changes/file", s.handleTurnPatch)
	s.mux.HandleFunc("GET /api/tasks/{id}/usage", s.handleTurnUsage)
	s.mux.HandleFunc("GET /api/tasks/{id}/conversation-usage", s.handleConversationUsage)
	s.mux.HandleFunc("GET /api/conversations", s.handleListConversations)
	s.mux.HandleFunc("GET /api/conversations/recent", s.handleRecentConversations)
	s.mux.HandleFunc("GET /api/history/search", s.handleHistorySearch)
	s.mux.HandleFunc("GET /api/history/projects/{id}", s.handleHistoryProject)
	s.mux.HandleFunc("GET /api/conversations/{id}", s.handleGetConversation)
	s.mux.HandleFunc("POST /api/conversations", s.handleCreateConversation)
	s.mux.HandleFunc("POST /api/conversations/{id}", s.handleUpdateConversation)
	s.mux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	s.mux.HandleFunc("POST /api/conversations/{id}/model", s.handleConversationModel)
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/steer", s.handleSteerTask)
	s.mux.HandleFunc("POST /api/direct/stop", s.handleDirectStop)
	s.mux.HandleFunc("POST /api/tasks/{id}/retry", s.handleRetryTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/delegate", s.handleDelegateSubtask)
	s.mux.HandleFunc("GET /api/tasks/{id}/stats", s.handleGetTaskStats)
	s.mux.HandleFunc("POST /api/tasks/{id}/compact", s.handleCompactTask)
	// Team Interruption & Pivot Workflows
	s.mux.HandleFunc("POST /api/team/stop", s.handleTeamStopAll)
	s.mux.HandleFunc("POST /api/team/pivot", s.handleTeamPivot)
	s.memoryProjectRoutes()
	s.memoryManagementRoutes()
	s.mux.HandleFunc("GET /api/events", s.handleSSEEvents)

	// Workspace File Operations
	s.mux.HandleFunc("GET /api/files", s.handleListFiles)
	s.mux.HandleFunc("GET /api/file", s.handleReadFile)
	s.mux.HandleFunc("GET /api/files/download", s.handleRemoteDownload)
	s.mux.HandleFunc("POST /api/file", s.handleSaveFile)
	s.mux.HandleFunc("GET /api/diff", s.handleFileDiff)
	s.registerEnhancementRoutes()

	// Embedded Static Frontend
	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		s.mux.Handle("/", fileServer)
	}
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, revisions, err := s.store.ListProjectsWithBindings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := listProjectBindings(projects, revisions)
	writeJSON(w, http.StatusOK, visible)
}

type employeeResponse struct {
	core.Employee
	Enabled                   bool                     `json:"enabled"`
	FastModeSupported         bool                     `json:"fast_mode_supported"`
	FallbackFastModeSupported bool                     `json:"fallback_fast_mode_supported"`
	Capabilities              core.RuntimeCapabilities `json:"capabilities"`
	PresetCopy                *store.PresetCopy        `json:"preset_copy,omitempty"`
}

func (s *Server) handleListEmployees(w http.ResponseWriter, r *http.Request) {
	employees, err := s.store.ListEmployees(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resolver := piruntime.NewFastModeResolver(s.agentDir())
	list := make([]employeeResponse, 0, len(employees))
	for _, emp := range employees {
		list = append(list, s.employeeView(emp, resolver))
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleUpsertEmployee(w http.ResponseWriter, r *http.Request) {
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
	if err := core.ValidateToolCapabilities(req.ToolCapabilities); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if v, present := fields["dispatch_focus"]; present && (string(v) == "null" || !utf8.Valid(v)) {
		writeError(w, http.StatusBadRequest, store.ErrInvalidDispatchFocus.Error())
		return
	}
	if string(fields["thinking_level"]) == "null" {
		writeError(w, http.StatusBadRequest, "thinking_level must be a string")
		return
	}
	fallback, err := parseFallbackFields(fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fast, err := parseFastModeField(fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := http.StatusOK
	if id == "" { // collection POST permits a client-provided ID (upsert)
		status = http.StatusCreated
		id = req.ID
		if id == "" {
			id = core.NewID("bot")
		}
	}
	s.employeeMu.Lock()
	defer s.employeeMu.Unlock()
	existing, err := s.store.GetEmployee(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load role configuration")
		return
	}
	primaryChanged := existing == nil
	if existing != nil {
		oldProvider, oldModel := existing.ProviderID, existing.ModelID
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
		if _, present := fields["provider_id"]; present {
			existing.ProviderID = req.ProviderID
		}
		if _, present := fields["model_id"]; present {
			existing.ModelID = req.ModelID
		}
		primaryChanged = oldProvider != existing.ProviderID || oldModel != existing.ModelID
		if _, present := fields["thinking_level"]; present {
			existing.ThinkingLevel = req.ThinkingLevel
		}
		if _, present := fields["instructions"]; present {
			existing.Instructions = req.Instructions
		}
		if _, present := fields["dispatch_focus"]; present {
			existing.DispatchFocus = req.DispatchFocus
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
		req = *existing
	} else if status == http.StatusCreated {
		if req.Name == "" {
			req.Name = "新工程师"
		}
		if req.Role == "" {
			req.Role = "backend"
		}
	}
	req.ID = id
	if value, present := fields["enabled"]; present {
		switch string(value) {
		case "true":
			if !req.HasConfiguredModel() {
				writeError(w, http.StatusBadRequest, "configure a provider and model before enabling this Bot")
				return
			}
			req.Disabled = false
		case "false":
			req.Disabled = true
		default:
			writeError(w, http.StatusBadRequest, "enabled must be a boolean")
			return
		}
	}
	if existing == nil {
		// Apply new fallback settings against an empty profile, not the raw request.
		req.FallbackProviderID, req.FallbackModelID = "", ""
	}
	if err := s.applyEmployeeModelSettings(&req, fields, fast, fallback, primaryChanged); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpsertEmployee(r.Context(), &req); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrInvalidDispatchFocus) || errors.Is(err, store.ErrInvalidFallbackModel) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, status, s.employeeView(req, piruntime.NewFastModeResolver(s.agentDir())))
}
func (s *Server) handleDeleteEmployee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "employee ID required")
		return
	}
	s.employeeMu.Lock()
	defer s.employeeMu.Unlock()
	if err := s.store.DeleteEmployee(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetModels(w http.ResponseWriter, r *http.Request) {
	models, err := piruntime.ListModels(s.agentDir())
	if err != nil {
		models = []piruntime.ModelInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": append(models, s.antigravityModels()...)})
}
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

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Runtime helpers and project-scoped files/events live in separate files.

func (s *Server) agentDir() string {
	if s.engine != nil && s.engine.AgentDir() != "" {
		return s.engine.AgentDir()
	}
	if s.services.DataDir != "" {
		return filepath.Join(s.services.DataDir, "agent")
	}
	return ".botsteam/agent"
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
	// Model lists rarely say whether a model reasons; use published catalog
	// metadata only to turn it off. The editor keeps any saved value.
	view := modelcatalog.Default().View()
	for i := range models {
		if models[i].Reasoning && view.NoReasoning(req.ID, req.BaseURL, models[i].ID) {
			models[i].Reasoning = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"models": models,
	})
}

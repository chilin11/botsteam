package api

import (
	"botsteam/internal/browserhost"
	"botsteam/internal/codeindex"
	"botsteam/internal/codequery"
	"botsteam/internal/readbatch"
	"encoding/json"
	"io/fs"
	"net/http"
	"path/filepath"
	"sync"
	"time"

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
	sideChatReads         sync.Map // RunID -> *sideChatBudget, removed on Run cancellation
	sideChatLeases        sync.Map // authenticated SideChatTarget -> renewal channel
	webSearchMu           sync.Mutex
	keenable              keenableHandshake
	webSearchHTTP         *http.Client // optional isolated transport for fixtures
	toolStateMu           sync.Mutex
	codeIndex             codeindex.Index
	codeQueryPool         *codequery.Pool
	readCache             *readbatch.Cache
}

func (s *Server) ensureCodeQueryPool() *codequery.Pool {
	s.toolStateMu.Lock()
	defer s.toolStateMu.Unlock()
	if s.codeQueryPool == nil {
		s.codeQueryPool = codequery.NewPool(4, 120*time.Second)
	}
	return s.codeQueryPool
}

func (s *Server) ensureReadCache() *readbatch.Cache {
	s.toolStateMu.Lock()
	defer s.toolStateMu.Unlock()
	if s.readCache == nil {
		s.readCache = readbatch.NewCache(256)
	}
	return s.readCache
}

// Close releases server-owned background pools (e.g., pooled language servers).
func (s *Server) Close() {
	s.toolStateMu.Lock()
	pool := s.codeQueryPool
	s.codeQueryPool = nil
	s.toolStateMu.Unlock()
	if pool != nil {
		pool.Close()
	}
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
	srv.mux.HandleFunc("GET /api/storage", srv.storageStatus)
	srv.mux.HandleFunc("POST /api/storage/prune", srv.storagePrune)
	srv.mux.HandleFunc("PUT /api/storage/settings", srv.storageSettings)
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
	s.mux.HandleFunc("POST /api/employees/batch/compaction", s.handleEmployeeCompaction)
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
	s.mux.HandleFunc("POST /api/providers/test-inference", s.handleTestInference)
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
	s.mux.HandleFunc("GET /api/mobile/sync", s.handleMobileSync)
	s.mux.HandleFunc("GET /api/mobile/events", s.handleMobileEvents)
	s.mux.HandleFunc("GET /api/mobile/thinking", s.handleMobileThinking)
	s.mux.HandleFunc("GET /api/side-chat/status", s.sideChatStatus)
	s.mux.HandleFunc("POST /api/side-chat", s.sideChat)
	s.mux.HandleFunc("POST /api/side-chat/cancel", s.cancelSideChat)

	// Workspace File Operations
	s.mux.HandleFunc("GET /api/files", s.handleListFiles)
	s.mux.HandleFunc("GET /api/file", s.handleReadFile)
	s.mux.HandleFunc("GET /api/files/download", s.handleRemoteDownload)
	s.mux.HandleFunc("POST /api/file", s.handleSaveFile)
	s.mux.HandleFunc("GET /api/diff", s.handleFileDiff)
	s.registerEnhancementRoutes()

	// Embedded Static Frontend
	if s.webFS != nil {
		s.mux.Handle("/", staticAssets(s.webFS))
	}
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

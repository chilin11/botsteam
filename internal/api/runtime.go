package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"botsteam/internal/permissions"
)

func (s *Server) extraRoutes() {
	s.mux.HandleFunc("GET /api/pi/cache-warming", s.handleCacheWarming)
	s.mux.HandleFunc("POST /api/pi/cache-warming", s.handleCacheWarming)
	s.mux.HandleFunc("POST /api/models/metadata", s.handleModelMetadata)
	s.mux.HandleFunc("GET /api/models/catalog", s.handleModelCatalogStatus)
	s.mux.HandleFunc("POST /api/models/catalog/refresh", s.handleModelCatalogRefresh)
	s.mux.HandleFunc("GET /api/mcp", s.handleGetMCP)
	s.mux.HandleFunc("POST /api/mcp", s.handleSaveMCP)
	s.mux.HandleFunc("POST /api/mcp/test", s.handleTestMCP)
	s.mux.HandleFunc("GET /api/permissions", func(w http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("project_id"); id != "" {
			p, err := s.store.GetProject(r.Context(), id)
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			if core.IsDirectorylessProject(p) {
				writeError(w, 400, store.ErrDirectoryRequired.Error())
				return
			}
		}
		if s.services.Permissions == nil {
			writeJSON(w, 200, []permissions.Request{})
			return
		}
		writeJSON(w, 200, s.services.Permissions.List(r.URL.Query().Get("project_id")))
	})
	s.mux.HandleFunc("POST /api/permissions/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Allow *bool  `json:"allow"`
			Scope string `json:"scope"`
		}
		if decode(r, &req) != nil || req.Allow == nil {
			writeError(w, 400, "explicit allow boolean required")
			return
		}
		if s.services.Permissions == nil {
			writeError(w, 503, "approval broker unavailable")
			return
		}
		if err := s.services.Permissions.ResolveScope(r.PathValue("id"), *req.Allow, req.Scope); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	s.mux.HandleFunc("GET /api/plugins", func(w http.ResponseWriter, r *http.Request) {
		if s.services.Plugins == nil {
			writeJSON(w, 200, []any{})
			return
		}
		writeJSON(w, 200, s.services.Plugins.List())
	})
	s.mux.HandleFunc("POST /api/plugins/reload", func(w http.ResponseWriter, r *http.Request) {
		if s.services.Plugins == nil {
			writeError(w, 503, "plugins unavailable")
			return
		}
		if err := s.services.Plugins.Reload(); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, s.services.Plugins.List())
	})
	s.mux.HandleFunc("POST /api/plugins/{id}/enable", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if decode(r, &req) != nil || req.Enabled == nil {
			writeError(w, 400, "explicit enabled boolean required")
			return
		}
		if s.services.Plugins == nil {
			writeError(w, 503, "plugins unavailable")
			return
		}
		if err := s.services.Plugins.Enable(r.PathValue("id"), *req.Enabled); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		audit, _ := json.Marshal(map[string]any{"plugin_id": r.PathValue("id"), "enabled": *req.Enabled})
		_, _ = s.store.RecordEvent(r.Context(), "", "", "plugin_enable", string(audit))
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	// Explicit user action only: replace one installed package with the copy
	// shipped in this app build. Never triggered by startup or by a Bot.
	s.mux.HandleFunc("POST /api/plugins/{id}/update", func(w http.ResponseWriter, r *http.Request) {
		if s.services.Plugins == nil {
			writeError(w, 503, "plugins unavailable")
			return
		}
		if err := s.services.Plugins.UpdateBundled(r.PathValue("id")); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		audit, _ := json.Marshal(map[string]any{"plugin_id": r.PathValue("id"), "updated_from_bundle": true})
		_, _ = s.store.RecordEvent(r.Context(), "", "", "plugin_update", string(audit))
		writeJSON(w, 200, s.services.Plugins.List())
	})
	s.mux.HandleFunc("POST /api/skills", s.handleCreateSkill)
	s.mux.HandleFunc("GET /api/skills/{id}", s.handleSkillDetail)
	s.mux.HandleFunc("GET /api/skills", func(w http.ResponseWriter, r *http.Request) {
		projectID := r.URL.Query().Get("project_id")
		if projectID == "" {
			writeError(w, 400, "project_id required")
			return
		}
		skills, err := s.engine.ListSkills(r.Context(), projectID, r.URL.Query().Get("employee_id"))
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, skills)
	})
}

// Only routing metadata is shared, never the broker's authorization decision.
// Install a new snapshot for each HTTP request, including lookup failures.
type runtimeProjectKey struct {
	server *Server
	id     string
}
type runtimeProjectSnapshot struct {
	project *core.Project
	err     error
}

func (s *Server) withRuntimeProject(ctx context.Context, id string) context.Context {
	p, err := s.store.GetProject(ctx, id)
	return context.WithValue(ctx, runtimeProjectKey{s, id}, runtimeProjectSnapshot{p, err})
}
func (s *Server) runtimeProject(ctx context.Context, id string) (*core.Project, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if snap, ok := ctx.Value(runtimeProjectKey{s, id}).(runtimeProjectSnapshot); ok {
		return snap.project, snap.err
	}
	return s.store.GetProject(ctx, id)
}

func (s *Server) serveRuntime(w http.ResponseWriter, r *http.Request, run permissions.Run) {
	if run.IsSideChat() {
		s.sideChatRuntime(w, r, run)
		return
	}
	if r.Method != "POST" {
		writeError(w, 405, "POST required")
		return
	}
	ctx, planning := engine.PlanningContext(r.Context(), run.Context, run.TaskID, run.RunID)
	if planning {
		if ctx == nil || !run.ReadOnly || !allowPlanningRequest(w, r) {
			writeError(w, 403, "plan_first_readonly")
			return
		}
		r = r.WithContext(ctx)
	}
	// Cancellation of either side cancels outstanding permission requests.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if err := s.validateRunRoot(ctx, run); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	// Enforce the host catalog even for direct bridge requests that bypass
	// Pi's loadout, discovery and codemode hooks. ACP uses its own socket.
	if catalog, ok := run.Context.Value(remotePiCatalogKey{}).([]string); ok {
		switch r.URL.Path {
		case "/api/runtime/ssh-tool", "/api/runtime/file", "/api/runtime/tool", "/api/runtime/run-log", "/api/runtime/validate-tool-arguments":
			r = r.WithContext(context.WithValue(ctx, remotePiCatalogKey{}, catalog))
		case "/api/runtime/browser":
			if !slices.Contains(catalog, "Browser") {
				writeError(w, 403, "Browser unavailable for SSH")
				return
			}
		}
	}
	stop := context.AfterFunc(run.Context, cancel)
	defer stop()
	if run.WorkspaceMissing != "" {
		switch r.URL.Path {
		case "/api/runtime/ssh-tool", "/api/runtime/file", "/api/runtime/read-version", "/api/runtime/browser", "/api/runtime/catalog", "/api/runtime/authorize":
			writeError(w, 403, missingWorkspaceMessage(run.WorkspaceMissing))
			return
		}
	}
	switch r.URL.Path {
	case "/api/runtime/planning-ready":
		var receipt struct {
			Challenge string   `json:"challenge"`
			Tools     []string `json:"tools"`
		}
		if !planning || decode(r, &receipt) != nil || !engine.ConfirmPlanningReady(ctx, receipt.Challenge, receipt.Tools) {
			writeError(w, 403, "plan_first_readonly_unavailable")
			return
		}
		writeJSON(w, 200, map[string]bool{"ready": true})
	case "/api/runtime/run-log":
		if permissions.IsRemoteRootKey(run.Root) {
			s.ServeSSHRunLog(ctx, w, r, run)
		} else {
			s.ServeRuntimeRunLog(ctx, w, r, run)
		}
	case "/api/runtime/command-job":
		s.ServeRuntimeCommandJob(ctx, w, r, run)
	case "/api/runtime/ssh-tool":
		s.serveSSHTool(ctx, w, r, run)
	case "/api/runtime/file":
		ctx = s.withRuntimeProject(ctx, run.ProjectID)
		if s.runtimeIsSSH(ctx, run) {
			s.serveSSHFile(ctx, w, r, run)
			return
		}
		s.serveRuntimeFile(ctx, w, r, run)
	case "/api/runtime/read-version":
		var raw json.RawMessage
		if !decodeToolEnvelope(w, r, &raw) {
			return
		}
		s.serveReadVersionCheck(ctx, w, run, raw)
	case "/api/runtime/model-observation":
		s.serveModelObservation(w, r.WithContext(ctx), run)
	case "/api/runtime/browser":
		if !run.AllowsTool("Browser") {
			writeError(w, 403, "Browser is disabled for this role")
			return
		}
		s.serveBrowser(ctx, w, r, run)
	case "/api/runtime/catalog":
		if run.ReadOnly {
			writeError(w, 403, "plugin catalog is disabled for read-only tasks")
			return
		}
		if s.runtimeIsSSH(ctx, run) {
			writeError(w, 403, "plugin catalog unavailable for SSH workspaces")
			return
		}
		var req struct {
			PluginID string `json:"plugin_id"`
		}
		if decode(r, &req) != nil {
			writeError(w, 400, "invalid catalog request")
			return
		}
		if s.services.Plugins == nil {
			writeJSON(w, 200, map[string]any{"detail": "full", "plugins": []any{}})
			return
		}
		catalog, err := s.services.Plugins.Catalog(req.PluginID)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, catalog)
	case "/api/runtime/release":
		var req struct {
			CallID string `json:"call_id"`
			Failed bool   `json:"failed"`
		}
		if decode(r, &req) != nil {
			writeError(w, 400, "invalid release")
			return
		}
		if req.Failed {
			s.services.Permissions.ReleaseFailed(run, req.CallID)
		} else {
			s.services.Permissions.Release(run, req.CallID)
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/api/runtime/authorize":
		ctx = s.withRuntimeProject(ctx, run.ProjectID)
		if s.runtimeIsSSH(ctx, run) {
			writeError(w, 403, "SSH tools must use the remote executor; no local fallback")
			return
		}
		var req struct {
			CallID string          `json:"call_id"`
			Tool   string          `json:"tool"`
			Input  json.RawMessage `json:"input"`
		}
		if !decodeToolEnvelope(w, r, &req) {
			return
		}
		if req.CallID == "" {
			writeError(w, 400, "invalid authorization request")
			return
		}
		if !run.AllowsTool(req.Tool) {
			writeError(w, 403, "tool category is disabled for this role")
			return
		}
		if !normalizeToolRequest(w, req.Tool, &req.Input) {
			return
		}
		if req.Tool == "read" || req.Tool == "write" || req.Tool == "edit" {
			if err := exactNativeFilePath(req.Input); err != nil {
				writeError(w, 403, err.Error())
				return
			}
		}
		cap, resource, reason, err := s.builtinPermissionContext(ctx, run, req.Tool, req.Input)
		if err != nil {
			writeError(w, 403, err.Error())
			return
		}
		if cap == "file_read" {
			// Native Pi can try alternate spellings for a missing path. Authorize
			// only an exact, already-checked regular target, never a fallback.
			if st, statErr := os.Lstat(resource); statErr != nil || !st.Mode().IsRegular() {
				writeError(w, 403, "an exact regular project file is required")
				return
			}
			if filePermissionClass(run.Root, resource) == permissions.PathApprovalOnce {
				if err = s.services.Permissions.AskFileOnce(ctx, run, req.CallID, "read", resource); err != nil {
					writeError(w, 403, err.Error())
					return
				}
			}
			resp := map[string]any{"allow": true}
			if warn := concurrentEditWarning(s.services.Permissions, run, filepath.Clean(resource)); warn != "" {
				resp["concurrent_edit_warning"] = warn
			}
			writeJSON(w, 200, resp)
			return
		}
		// Parallel teammates share the workspace: writes are owned and serialized per
		// file; shell/MCP calls are not globally serialized (approval still applies).
		if cap == "file_write" {
			if err = s.services.Permissions.BeginFile(ctx, run, req.CallID, filepath.Clean(resource)); err != nil {
				writeError(w, 403, err.Error())
				return
			}
		}
		if cap == "file_write" && filePermissionClass(run.Root, resource) == permissions.PathApprovalOnce {
			err = s.services.Permissions.AskFileOnce(ctx, run, req.CallID, req.Tool, resource)
		} else {
			err = s.services.Permissions.Ask(ctx, run, cap, resource, reason)
		}
		if err != nil {
			s.services.Permissions.Abort(run, req.CallID)
			writeError(w, 403, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"allow": true})
	case "/api/runtime/validate-tool-arguments":
		// The Pi wrapper can submit the original model arguments here before
		// constructing an edit snapshot or dropping SSH read-only fields.
		var req struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		}
		if !decodeToolEnvelope(w, r, &req) {
			return
		}
		normalized, failure := normalizeToolArguments(req.Name, req.Args)
		if failure != nil {
			writeArgumentFailure(w, failure)
			return
		}
		req.Args = normalized
		if req.Name != "read" && reservedLogPath(req.Name, req.Args) {
			writeError(w, 403, "run log is read-only")
			return
		}
		if req.Name == "" || !run.AllowsTool(req.Name) {
			writeError(w, 403, "tool category is disabled for this role")
			return
		}
		writeJSON(w, 200, map[string]json.RawMessage{"args": req.Args})
	case "/api/runtime/tool":
		var req struct {
			Name   string          `json:"name"`
			CallID string          `json:"call_id"`
			Args   json.RawMessage `json:"args"`
		}
		if !decodeToolEnvelope(w, r, &req) {
			return
		}
		if len(req.Args) > 128*1024 {
			writeError(w, 400, "invalid tool request")
			return
		}
		if !run.AllowsTool(req.Name) {
			writeError(w, 403, "tool category is disabled for this role")
			return
		}
		if !normalizeToolRequest(w, req.Name, &req.Args) {
			return
		}
		if run.WorkspaceMissing != "" && workspaceRuntimeTool(req.Name, req.Args) {
			writeError(w, 403, missingWorkspaceMessage(run.WorkspaceMissing))
			return
		}
		if req.Name == "code_query" {
			s.serveCodeQuery(ctx, w, run, req.Args)
			return
		}
		switch req.Name {
		case "read_batch":
			s.serveReadBatch(ctx, w, run, req.CallID, req.Args)
			return
		case "code_context":
			s.serveCodeContext(ctx, w, run, req.Args)
			return
		case "test_impact":
			s.serveTestImpact(ctx, w, run, req.Args)
			return
		case "git_inspect":
			s.serveGitInspect(ctx, w, run, req.Args)
			return
		case "apply_patch":
			s.serveApplyPatch(ctx, w, run, req.CallID, req.Args)
			return
		}
		if req.Name == "GenerateImages" {
			s.serveGenerateImages(ctx, w, r, run, req.CallID, req.Args)
			return
		}
		var result any
		ctx = s.withRuntimeProject(ctx, run.ProjectID)
		if s.runtimeIsSSH(ctx, run) {
			switch req.Name {
			case "plugin_call", "computer_screenshot", "computer_action", "BrowserPreview", "context_compact", "preview_service":
				writeError(w, 403, "tool unavailable for SSH workspaces")
				return
			case "preview_file":
				out, err := s.remotePreviewRequest(ctx, run, req.Args)
				if err != nil {
					remoteError(w, err)
				} else {
					writeJSON(w, 200, out)
				}
				return
			}
		}
		var err error
		switch req.Name {
		case "web_fetch":
			s.serveWebFetch(ctx, w, run, req.Args)
			return
		case "web_search":
			s.serveWebSearch(ctx, w, run, req.Args)
			return
		case "BrowserPreview":
			s.serveBrowserPreview(ctx, w, r, run, req.Args)
			return
		case "preview_service":
			s.serveRuntimePreviewService(ctx, w, r, run, req.CallID, req.Args)
			return
		}
		if req.Name == "preview_file" {
			if _, rootErr := s.projectRoot(r.WithContext(ctx), run.ProjectID); rootErr != nil {
				writeError(w, 400, rootErr.Error())
				return
			}
			var args struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(req.Args, &args) != nil || s.allowedFile(run.Root, args.Path) != nil || permissions.ClassifyPath(args.Path) != permissions.PathNormal {
				writeError(w, 403, "allowed relative project file required")
				return
			}
			dir, openErr := os.OpenRoot(run.Root)
			if openErr != nil {
				writeError(w, 404, "project unavailable")
				return
			}
			st, statErr := dir.Stat(args.Path)
			dir.Close()
			if statErr != nil || !st.Mode().IsRegular() {
				writeError(w, 404, "preview file does not exist")
				return
			}
			event := map[string]any{"path": args.Path}
			if target, ok := engine.PreparedExecution(run.Context); ok {
				event["binding_id"] = target.Ref.BindingID
				event["generation"] = target.Ref.Generation
				event["selection_revision"] = target.Ref.SelectionRevision
				event["conversation_id"] = target.ConversationID
			}
			raw, _ := json.Marshal(event)
			if _, err := s.store.RecordEvent(ctx, run.TaskID, run.RunID, "workspace_preview", string(raw)); err != nil {
				writeError(w, 500, "preview event failed")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "path": args.Path, "status": "preview_requested", "note": "File exists; preview requested in the workbench. This is not visual verification."})
			return
		}
		if req.Name == "repo_map" || req.Name == "grep" || req.Name == "find" || req.Name == "ls" {
			s.serveSearchTool(ctx, w, run, req.Name, req.Args)
			return
		}
		if req.Name == "todo_write" {
			s.serveTodoWrite(ctx, w, run, req.Args)
			return
		}
		if req.Name == "ask_user" {
			s.serveAskUser(ctx, w, run, req.CallID, req.Args)
			return
		}
		if req.Name == "computer_screenshot" || req.Name == "computer_action" {
			s.serveComputerUse(ctx, w, run, req.Name, req.Args)
			return
		}
		if req.Name == "plugin_call" {
			var args struct {
				PluginID string          `json:"plugin_id"`
				Tool     string          `json:"tool"`
				Input    json.RawMessage `json:"input"`
			}
			if json.Unmarshal(req.Args, &args) != nil || s.services.Plugins == nil {
				writeError(w, 400, "invalid plugin call")
				return
			}
			result, err = s.services.Plugins.Call(ctx, run, req.CallID, args.PluginID, args.Tool, args.Input)
		} else {
			if req.Name == "loop_create" {
				if err = s.authorizeLoopCreate(ctx, run, req.CallID, req.Args); err != nil {
					writeError(w, 403, err.Error())
					return
				}
			}
			result, err = s.engine.RuntimeTool(engine.WithRuntimeRun(ctx, run.RunID), run.TaskID, req.Name, req.Args)
		}
		if err != nil {
			if req.Name == "memory_save" || req.Name == "memory_forget" || req.Name == "memory_list" {
				memoryWriteError(w, err)
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, result)
	default:
		writeError(w, 404, "unknown runtime endpoint")
	}
}

// authorizeLoopCreate keeps an ordinary chat's permissions meaningful: a Loop runs
// every tool without asking, so a Bot may only schedule one where it already has
// the terminal grant or the user agrees. Plans made in the Loop panel skip this.
func (s *Server) authorizeLoopCreate(ctx context.Context, run permissions.Run, callID string, args json.RawMessage) error {
	resource := "Create Loop: " + permissions.SafeText(string(args), 2000)
	const reason = "Schedules an automatic plan. Its runs use every tool, including terminal, sudo and publishing, without asking you again."
	if !run.AllowsPermission("shell") {
		// Network is only the prompt category, never authority to schedule.
		return s.services.Permissions.AskOnce(ctx, run, callID, "network", resource, reason)
	}
	return s.services.Permissions.Ask(ctx, run, "shell", resource, reason)
}

// missingWorkspaceMessage is returned to the model for every workspace tool in a
// Run whose project folder was deleted or moved; chat itself keeps working.
func missingWorkspaceMessage(path string) string {
	return "Project directory no longer exists: " + path + " (deleted or moved). File, shell, search, preview, Browser, MCP and plugin tools are unavailable in this run. Do not retry; tell the user to restore the folder or choose another directory."
}

// workspaceRuntimeTool reports bridge tools that need the project folder.
func workspaceRuntimeTool(name string, args json.RawMessage) bool {
	switch name {
	case "preview_file", "BrowserPreview", "preview_service", "plugin_call", "computer_screenshot", "computer_action", "grep", "find", "ls", "code_query", "repo_map", "read_batch", "code_context", "test_impact", "git_inspect", "apply_patch":
		return true
	case "GenerateImages":
		var req struct {
			OutputPath string `json:"output_path"`
		}
		_ = json.Unmarshal(args, &req)
		return strings.TrimSpace(req.OutputPath) != "" // chat-only generation needs no folder
	}
	return false
}

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

// One browser sign-in at a time; it may wait minutes for the user.
var mcpSignInMu sync.Mutex

func (s *Server) mcpProject(w http.ResponseWriter, r *http.Request, id string, needRoot bool) (string, bool) {
	project, err := s.store.GetProject(r.Context(), id)
	if id == "" || err != nil || project == nil {
		writeError(w, 404, "project not found")
		return "", false
	}
	if core.IsDirectorylessProject(project) {
		writeError(w, 400, store.ErrDirectoryRequired.Error())
		return "", false
	}
	if s.services.MCP == nil {
		writeError(w, 503, "MCP configuration unavailable")
		return "", false
	}
	if !needRoot {
		return "", true // configuration is keyed by project, not by its folder
	}
	if project.Workspace.IsRemote() {
		writeError(w, 400, "host MCP connection tests require a local project; SSH paths are not host directories")
		return "", false
	}
	if writeRootUnavailable(w, core.LocalRootUnavailable(project)) {
		return "", false
	}
	root, err := filepath.Abs(project.RootPath)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		writeError(w, 400, "project workspace unavailable")
		return "", false
	}
	return root, true
}

// mcpScope resolves scope=global (project optional: it only supplies the
// workspace root for ${workspaceFolder} when testing) or a project.
func (s *Server) mcpScope(w http.ResponseWriter, r *http.Request, scope, project string, needRoot bool) (string, bool) {
	if scope != "global" {
		return s.mcpProject(w, r, project, needRoot)
	}
	if s.services.MCP == nil {
		writeError(w, 503, "MCP configuration unavailable")
		return "", false
	}
	if project == "" || !needRoot {
		return "", true
	}
	return s.mcpProject(w, r, project, true)
}

type mcpGlobalView struct {
	mcpconfig.Config
	SignedIn []string `json:"signed_in"`
}

// mcpProjectView keeps the original {revision, servers} fields for older
// clients and adds the inherited global servers and per-project overrides.
type mcpProjectView struct {
	mcpconfig.Config
	mcpconfig.RunSelection
	SignedIn []string      `json:"signed_in"`
	Global   mcpGlobalView `json:"global"`
}

func (s *Server) mcpView(scope, project string) (any, error) {
	m := s.services.MCP
	if scope == "global" {
		global, err := m.GetGlobal()
		if err != nil {
			return nil, err
		}
		return mcpGlobalView{Config: global, SignedIn: m.SignedIn(global.Servers)}, nil
	}
	config, global, selection, err := m.ProjectStatus(project)
	if err != nil {
		return nil, err
	}
	globalView := mcpGlobalView{Config: global, SignedIn: m.SignedIn(global.Servers)}
	return mcpProjectView{Config: config, RunSelection: selection, SignedIn: m.SignedIn(config.Servers), Global: globalView}, nil
}
func mcpStatus(err error) int {
	if errors.Is(err, mcpconfig.ErrConflict) {
		return 409
	}
	return 400
}
func (s *Server) handleGetMCP(w http.ResponseWriter, r *http.Request) {
	scope, id := r.URL.Query().Get("scope"), r.URL.Query().Get("project_id")
	if _, ok := s.mcpScope(w, r, scope, id, false); !ok {
		return
	}
	view, err := s.mcpView(scope, id)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, view)
}
func (s *Server) handleSaveMCP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope         string             `json:"scope"`
		ProjectID     string             `json:"project_id"`
		Revision      int                `json:"revision"`
		Servers       []mcpconfig.Server `json:"servers"`
		GlobalEnabled map[string]bool    `json:"global_enabled"` // absent keeps stored overrides
	}
	r.Body = http.MaxBytesReader(w, r.Body, mcpconfig.MaxBytes)
	if decode(r, &req) != nil {
		writeError(w, 400, "invalid bounded MCP configuration")
		return
	}
	if _, ok := s.mcpScope(w, r, req.Scope, req.ProjectID, false); !ok {
		return
	}
	var err error
	if req.Scope == "global" {
		_, err = s.services.MCP.SaveGlobal(req.Revision, req.Servers)
	} else {
		_, err = s.services.MCP.SaveProject(req.ProjectID, req.Revision, req.Servers, req.GlobalEnabled)
	}
	if err != nil {
		writeError(w, mcpStatus(err), err.Error())
		return
	}
	view, err := s.mcpView(req.Scope, req.ProjectID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, view)
}

// handleTestMCP serves action "test" (default; native discovery only),
// "signin" (native OAuth in the system browser, tokens in BotsTeam's private
// store) and "signout". All require explicit confirmation and the saved revision.
func (s *Server) handleTestMCP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope     string `json:"scope"`
		ProjectID string `json:"project_id"`
		ServerID  string `json:"server_id"`
		Revision  int    `json:"revision"`
		Confirm   bool   `json:"confirm"`
		Action    string `json:"action"`
	}
	if decode(r, &req) != nil || !req.Confirm || req.ServerID == "" {
		writeError(w, 400, "explicit confirmation and saved MCP server required")
		return
	}
	switch req.Action {
	case "signin", "signout":
		s.mcpSignIn(w, r, req.Scope, req.ProjectID, req.ServerID, req.Revision, req.Action == "signin")
		return
	case "", "test":
	default:
		writeError(w, 400, "unknown MCP action")
		return
	}
	root, ok := s.mcpScope(w, r, req.Scope, req.ProjectID, true)
	if !ok {
		return
	}
	if !s.mcpProbeMu.TryLock() {
		writeError(w, 409, "another MCP connection test is still running")
		return
	}
	defer s.mcpProbeMu.Unlock()
	var snapshot []byte
	var err error
	if req.Scope == "global" {
		snapshot, _, err = s.services.MCP.SnapshotGlobal(root, req.ServerID, req.Revision)
	} else {
		snapshot, _, err = s.services.MCP.Snapshot(req.ProjectID, root, req.ServerID, req.Revision)
	}
	if err != nil {
		writeError(w, mcpStatus(err), err.Error())
		return
	}
	result, err := piruntime.ProbeMCP(r.Context(), s.services.PiPath, s.services.ExtensionPath, snapshot)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	if req.Scope != "global" && len(result.Servers) == 1 && result.Servers[0].ID == req.ServerID {
		s.services.MCP.RememberCatalog(req.ProjectID, req.ServerID, snapshot, result.Catalog)
	}
	writeJSON(w, 200, result)
}
func (s *Server) mcpSignIn(w http.ResponseWriter, r *http.Request, scope, project, id string, revision int, signIn bool) {
	if _, ok := s.mcpScope(w, r, scope, project, false); !ok {
		return
	}
	m := s.services.MCP
	url, entry, err := m.SignInTarget(scope, project, id, revision)
	if err != nil {
		writeError(w, mcpStatus(err), err.Error())
		return
	}
	if !signIn {
		removed, err := m.SignOut(id, url)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"signed_in": false, "removed": removed})
		return
	}
	if !mcpSignInMu.TryLock() {
		writeError(w, 409, "another MCP sign-in is still waiting for the browser")
		return
	}
	defer mcpSignInMu.Unlock()
	if err := m.EnsureOAuthStore(); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if err := piruntime.MCPSignIn(r.Context(), s.services.PiPath, m.OAuthDir(), id, entry, 5*time.Minute, nil); err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"signed_in": true})
}

package api

import (
	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) browserRoutes() {
	s.mux.HandleFunc("GET /api/browser/context", s.handleBrowserContext)
	s.mux.HandleFunc("POST /api/browser/forward", s.handleBrowserForward)
	s.mux.HandleFunc("GET /api/browser-host/poll", s.handleBrowserPoll)
	s.mux.HandleFunc("POST /api/browser-host/result", s.handleBrowserResult)
	s.mux.HandleFunc("POST /api/browser-host/state", s.handleBrowserState)
	s.mux.HandleFunc("POST /api/browser-host/file-target", s.handleFileTarget)
}
func (s *Server) handleBrowserPoll(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("ready") == "1" {
		s.services.Browser.Heartbeat()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	cmd, err := s.services.Browser.Poll(r.Context())
	if err != nil {
		status := 503
		if errors.Is(err, browserhost.ErrBusy) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	if cmd == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, cmd)
}
func (s *Server) handleBrowserResult(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  string          `json:"error,omitempty"`
	}
	if decode(r, &req) != nil || !browserhost.ValidScope(req.ID) || len(req.Error) > 4096 || len(req.Result) > browserhost.MaxResultBytes || (req.Error != "" && len(req.Result) > 0) {
		writeError(w, 400, "invalid Browser host result")
		return
	}
	if err := s.services.Browser.Complete(req.ID, req.Result, req.Error); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) handleBrowserState(w http.ResponseWriter, r *http.Request) {
	var state browserhost.State
	if decode(r, &state) != nil || s.services.Browser.SetState(state) != nil {
		writeError(w, 400, "invalid Browser host state")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// browserScope uses durable identities only. It is shared by UI context and run
// execution; no model-supplied scope/project/session ever enters a host command.
func (s *Server) browserScope(ctx context.Context, p *core.Project, t *core.Task, conversation, employee string) (string, error) {
	if p == nil {
		return "", errors.New("project not found")
	}
	if t != nil {
		if t.ProjectID != p.ID {
			return "", errors.New("task does not belong to project")
		}
		if conversation != "" && t.ConversationID != conversation {
			return "", errors.New("task does not belong to conversation")
		}
		if employee != "" && t.AssignedEmployeeID != employee {
			return "", errors.New("task does not belong to employee")
		}
		conversation = t.ConversationID
		employee = t.AssignedEmployeeID
	}
	if employee != "" {
		e, err := s.store.GetEmployee(ctx, employee)
		if err != nil || e == nil {
			return "", errors.New("employee not found")
		}
	}
	if core.IsDirectorylessProject(p) && (employee == "" || employee != p.DefaultEmployeeID) {
		return "", errors.New("directoryless chat does not belong to employee")
	}
	var identity []string
	if conversation != "" {
		c, err := s.store.GetConversation(ctx, conversation)
		if err != nil || c == nil || c.ProjectID != p.ID {
			return "", errors.New("conversation does not belong to project")
		}
		if core.IsDirectorylessProject(p) || t != nil && t.Channel == core.ChannelDirect {
			return "", errors.New("direct chat cannot use a project conversation")
		}
		identity = []string{"browser-v1", "conversation", p.ID, conversation}
	} else if core.IsDirectorylessProject(p) || t != nil && (t.Channel == core.ChannelDirect || t.Mode == core.ModeDirect && t.ParentID == "") || t == nil && employee != "" && (p.Mode != core.ModeLeader || employee != p.LeaderEmployeeID) {
		if employee == "" {
			return "", errors.New("employee_id required for direct Browser context")
		}
		identity = []string{"browser-v1", "direct", p.ID, employee, core.DirectorylessSessionGeneration(p)}
	} else {
		if t == nil {
			return "", errors.New("task_id required for a team chat without conversation_id")
		}
		seen := map[string]bool{}
		for t.ParentID != "" {
			if seen[t.ID] || len(seen) >= 64 {
				return "", errors.New("invalid task ancestry")
			}
			seen[t.ID] = true
			parent, err := s.store.GetTask(ctx, t.ParentID)
			if err != nil || parent == nil || parent.ProjectID != p.ID || parent.ConversationID != t.ConversationID {
				return "", errors.New("invalid task ancestry")
			}
			t = parent
		}
		identity = []string{"browser-v1", "root", p.ID, t.ID}
	}
	raw, _ := json.Marshal(identity)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]), nil
}

// GET /api/browser/context?project_id=...&conversation_id=...&employee_id=...&task_id=...
// Requires UI authentication. conversation_id wins for project chat; direct chat
// needs employee_id; legacy leader chat needs a real task_id. Optional task_id
// must match every supplied owner field. No navigation or permission is granted.
func (s *Server) handleBrowserContext(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, err := s.store.GetProject(r.Context(), q.Get("project_id"))
	if err != nil || p == nil {
		writeError(w, 400, "valid project_id required")
		return
	}
	var task *core.Task
	if id := q.Get("task_id"); id != "" {
		task, err = s.store.GetTask(r.Context(), id)
		if err != nil || task == nil {
			writeError(w, 400, "valid task_id required")
			return
		}
	}
	scope, err := s.browserScope(r.Context(), p, task, q.Get("conversation_id"), q.Get("employee_id"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	out := map[string]any{"available": !core.IsDirectorylessProject(p) && (strings.TrimSpace(p.RootPath) != "" || remoteProject(p)) && s.services.Browser.Available(), "scope": scope}
	if state := s.services.Browser.State(scope); state != nil {
		out["state"] = state
	}
	writeJSON(w, 200, out)
}
func appBrowserURL(raw, appHost string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	app, _, err := net.SplitHostPort(appHost)
	if err != nil {
		app = appHost
	}
	a := &url.URL{Scheme: "http", Host: appHost}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	appPort := a.Port()
	if appPort == "" {
		appPort = "80"
	}
	return port == appPort && (strings.EqualFold(u.Hostname(), strings.Trim(app, "[]")) || localHost(u.Host) && localHost(appHost))
}
func (s *Server) serveBrowser(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var input browserhost.Input
	if decode(r, &input) != nil {
		writeError(w, 400, "invalid Browser input; scope and project identity are server-owned")
		return
	}
	result, err := s.executeBrowser(ctx, run, input, r.Host)
	if err != nil {
		writeError(w, browserStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// browserFailure keeps the HTTP status a Pi Browser call receives; the ACP
// Browser endpoint returns only the message.
type browserFailure struct {
	status int
	msg    string
}

func (f *browserFailure) Error() string { return f.msg }
func browserFail(status int, msg string) error {
	return &browserFailure{status: status, msg: msg}
}
func browserStatus(err error) int {
	var f *browserFailure
	if errors.As(err, &f) {
		return f.status
	}
	return 502
}

// executeBrowser runs one validated action on the Run's chat-scoped page (the
// page shown in the Browser panel). appHost is the BotsTeam origin the guest
// must never be pointed at. Shared by Pi's HTTP route and the ACP endpoint.
func (s *Server) executeBrowser(ctx context.Context, run permissions.Run, input browserhost.Input, appHost string) (json.RawMessage, error) {
	input.Normalize()
	if err := input.Validate(); err != nil {
		return nil, browserFail(400, err.Error())
	}
	if input.Action == "navigate" && appBrowserURL(input.URL, appHost) {
		return nil, browserFail(403, "Browser cannot navigate to the BotsTeam app origin")
	}
	p, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil || p == nil {
		return nil, browserFail(403, "run project is unavailable")
	}
	if core.IsDirectorylessProject(p) || (strings.TrimSpace(p.RootPath) == "" && !remoteProject(p)) || strings.TrimSpace(run.Root) == "" {
		return nil, browserFail(400, store.ErrDirectoryRequired.Error()+" before using Browser")
	}
	scope, err := s.runBrowserScope(ctx, p, run)
	if err != nil {
		return nil, browserFail(403, err.Error())
	}
	if !s.services.Browser.Available() {
		return nil, browserFail(503, browserhost.ErrUnavailable.Error())
	}
	// Approval audit contains only the action; never text/expression/URL/HTML/images.
	if err = s.services.Permissions.Ask(ctx, run, input.Capability(), "Browser "+input.Action, "Operates this chat's isolated background browser. Page data may be sent to this Bot's model; control can change remote pages. Not an OS sandbox."); err != nil {
		return nil, browserFail(403, err.Error())
	}
	// In a remote SSH project localhost is the SSH host: reach the same remote
	// loopback port through a forward (only after approval) instead of this Mac.
	if input.Action == "navigate" && remoteProject(p) {
		rewritten, _, _, ok, err := s.forwardRemoteURL(p, scope, input.URL)
		if ok && err != nil {
			return nil, browserFail(503, "remote port forward unavailable: "+err.Error())
		}
		if ok {
			if appBrowserURL(rewritten, appHost) {
				return nil, browserFail(403, "Browser cannot navigate to the BotsTeam app origin")
			}
			input.URL = rewritten
		}
	}
	result, err := s.services.Browser.Execute(ctx, scope, input)
	if err != nil {
		status := 502
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			status = 504
		case errors.Is(err, browserhost.ErrUnavailable), errors.Is(err, browserhost.ErrBusy):
			status = 503
		}
		return nil, browserFail(status, err.Error())
	}
	// Only safe operational metadata goes to SQLite/SSE. Host page results go
	// straight to the model, not a durable event. The engine also redacts Browser results.
	audit, _ := json.Marshal(map[string]any{"action": input.Action, "status": "completed"})
	_, _ = s.store.RecordEvent(ctx, run.TaskID, run.RunID, "browser_action", string(audit))
	return result, nil
}

// runBrowserScope binds a Run to its real task's chat page (never model input).
func (s *Server) runBrowserScope(ctx context.Context, p *core.Project, run permissions.Run) (string, error) {
	task, err := s.store.GetTask(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
		return "", errors.New("run identity does not match its real task")
	}
	return s.browserScope(ctx, p, task, "", run.EmployeeID)
}

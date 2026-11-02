package api

import (
	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// In a remote SSH project, "localhost" means the SSH host, but the Browser is
// this machine's Chromium. Loopback URLs are therefore served through a Go
// direct-tcpip forward to the SAME remote loopback port, never silently through
// a local service. Forwards are reused per connection/project/port and close
// with the SSH connection; per-scope Electron isolation is not claimed.
type remoteForwardKey struct {
	connection, project string
	port                int
}

func forwardClosed(f *remotessh.Forward) bool {
	select {
	case <-f.Done():
		return true
	default:
		return false
	}
}

// ensureForward returns a live forward for this remote project's current
// connection epoch. The lifetime is the connection, not the caller's request.
func (r *RemoteService) ensureForward(p *core.Project, scope string, port int) (*remotessh.Forward, error) {
	if r == nil || r.Manager == nil || !remoteProject(p) {
		return nil, remotessh.ErrOffline
	}
	id, status, err := r.Connection(p.Workspace.AuthorityID)
	if err != nil {
		return nil, err
	}
	r.forwardMu.Lock()
	defer r.forwardMu.Unlock()
	if r.forwards == nil {
		r.forwards = map[remoteForwardKey]*remotessh.Forward{}
	}
	for key, f := range r.forwards {
		if forwardClosed(f) || key.connection == id && f.Epoch != status.Epoch {
			f.Close()
			delete(r.forwards, key)
		}
	}
	key := remoteForwardKey{connection: id, project: p.ID, port: port}
	if f := r.forwards[key]; f != nil {
		return f, nil
	}
	f, err := r.Manager.ForwardPort(context.Background(), id, p.ID, scope, port)
	if err != nil {
		return nil, err
	}
	r.forwards[key] = f
	return f, nil
}

// remoteLoopbackURL maps an http(s) loopback URL onto the local end of a
// forward to the same remote port. ok=false means the URL is not loopback and
// must be used unchanged. Only the port (and a non-127.0.0.1 loopback literal)
// changes; path, query and fragment are preserved.
func remoteLoopbackURL(raw string, ensure func(port int) (int, error)) (string, bool, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !localHost(u.Host) {
		return raw, false, nil
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	remotePort, err := strconv.Atoi(port)
	if err != nil || remotePort < 1 || remotePort > 65535 {
		return raw, false, nil
	}
	localPort, err := ensure(remotePort)
	if err != nil {
		return "", true, err
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		host = "127.0.0.1" // the forward listens on IPv4 loopback only
	}
	if localPort != remotePort || host != u.Hostname() {
		u.Host = net.JoinHostPort(host, strconv.Itoa(localPort))
	}
	return u.String(), true, nil
}

func (s *Server) forwardRemoteURL(p *core.Project, scope, raw string) (rewritten string, remotePort, localPort int, ok bool, err error) {
	rewritten, ok, err = remoteLoopbackURL(raw, func(port int) (int, error) {
		f, err := s.services.Remote.ensureForward(p, scope, port)
		if err != nil {
			return 0, err
		}
		remotePort, localPort = port, f.LocalPort
		return f.LocalPort, nil
	})
	return rewritten, remotePort, localPort, ok, err
}

// POST /api/browser/forward {project_id, conversation_id?, employee_id?, task_id?, url}
// Requires UI authentication + CSRF. Only remote SSH projects and loopback
// http(s) URLs are accepted; the response URL is what the panel navigates to.
func (s *Server) handleBrowserForward(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID      string `json:"project_id"`
		ConversationID string `json:"conversation_id"`
		EmployeeID     string `json:"employee_id"`
		TaskID         string `json:"task_id"`
		URL            string `json:"url"`
	}
	if decode(r, &req) != nil || len(req.URL) > 4096 {
		writeError(w, 400, "invalid Browser forward request")
		return
	}
	p, err := s.store.GetProject(r.Context(), req.ProjectID)
	if err != nil || p == nil {
		writeError(w, 400, "valid project_id required")
		return
	}
	if !remoteProject(p) {
		writeError(w, 400, "port forwarding is only for remote SSH projects")
		return
	}
	var task *core.Task
	if req.TaskID != "" {
		if task, err = s.store.GetTask(r.Context(), req.TaskID); err != nil || task == nil {
			writeError(w, 400, "valid task_id required")
			return
		}
	}
	scope, err := s.browserScope(r.Context(), p, task, req.ConversationID, req.EmployeeID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	rewritten, remotePort, localPort, ok, err := s.forwardRemoteURL(p, scope, req.URL)
	if !ok {
		writeError(w, 400, "only http(s) localhost URLs are forwarded")
		return
	}
	if err != nil {
		status := 502
		if errors.Is(err, remotessh.ErrOffline) {
			status = 503
		}
		writeError(w, status, "remote port forward unavailable: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"url": rewritten, "remote_port": remotePort, "local_port": localPort})
}

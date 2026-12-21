package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/remotessh"
)

// Local preview services belong to this backend process: they are stopped by
// StopPreviewServices on shutdown or by an explicit user stop. Remote services
// live in the SSH helper and end with that connection.
var localPreviews remotessh.PreviewServices

// StopPreviewServices stops every local preview service (backend shutdown).
func StopPreviewServices(ctx context.Context) error { return localPreviews.StopAll(ctx) }

func (s *Server) previewServiceRoutes() {
	s.mux.HandleFunc("GET /api/preview-services", s.handlePreviewServiceStatus)
	s.mux.HandleFunc("POST /api/preview-services", s.handlePreviewServiceAction)
	s.mux.HandleFunc("GET /api/remote/ports", s.handleRemotePorts)
}

func previewServiceError(w http.ResponseWriter, err error, remote bool) {
	switch {
	case errors.Is(err, remotessh.ErrPreviewServiceRunning):
		writeError(w, 409, err.Error())
	case errors.Is(err, remotessh.ErrUnsupported), errors.Is(err, remotessh.ErrPortsUnsupported):
		writeError(w, 501, err.Error())
	case remote:
		remoteError(w, err)
	default:
		writeError(w, 400, err.Error())
	}
}

// localPreviewEnv keeps the backend's login-shell toolchain but never hands
// app-internal BOTSTEAM_* variables to a user's dev server.
func localPreviewEnv(port int) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		if strings.HasPrefix(key, "BOTSTEAM_") || key == "PORT" {
			continue
		}
		env = append(env, kv)
	}
	if port > 0 {
		env = append(env, "PORT="+strconv.Itoa(port))
	}
	return env
}

func (s *Server) previewService(ctx context.Context, r *http.Request, projectID, op, command string, port int) (remotessh.PreviewServiceStatus, bool, error) {
	if p, remote := s.remoteFileProject(r, projectID); remote && !hasSelector(r.URL.Query()) {
		files, err := s.openRemoteFiles(ctx, p)
		if err != nil {
			return remotessh.PreviewServiceStatus{}, true, err
		}
		defer files.Close()
		controller, ok := files.(remotessh.PreviewServiceController)
		if !ok {
			return remotessh.PreviewServiceStatus{}, true, remotessh.ErrHelperOutdated
		}
		st, err := controller.PreviewService(ctx, op, remotessh.PreviewServiceRequest{Command: command, Port: port})
		st.Shell = remotessh.PreviewShell(p.Workspace.OS)
		return st, true, err
	}
	target, err := s.viewTarget(r, projectID)
	if err != nil {
		return remotessh.PreviewServiceStatus{}, false, err
	}
	var root string
	if target != nil {
		root = target.Root
	} else {
		root, err = s.projectRoot(r, projectID)
	}
	if err != nil {
		return remotessh.PreviewServiceStatus{}, false, err
	}
	key := "local:" + projectID
	if target != nil {
		key = managedServiceKey(target.Ref.BindingID, target.Ref.Generation)
	}
	shell := remotessh.PreviewShell(runtime.GOOS)
	switch op {
	case "status":
		st := localPreviews.Status(key)
		st.Shell = shell
		return st, false, nil
	case "stop":
		stop, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		st, err := localPreviews.Stop(stop, key)
		st.Shell = shell
		return st, false, err
	}
	leave, ok := s.workspaceGate.enter(workspaceClaim{roots: []string{root}})
	if !ok {
		return remotessh.PreviewServiceStatus{}, false, errors.New("workspace_busy")
	}
	defer leave()
	if err := remotessh.ValidatePreviewService(command, port); err != nil {
		return remotessh.PreviewServiceStatus{}, false, err
	}
	if target != nil {
		release, err := s.engine.PinExecution(ctx, *target)
		if err != nil {
			return remotessh.PreviewServiceStatus{}, false, err
		}
		defer release()
	}
	canonical, err := canonicalProjectRoot(root)
	if err != nil {
		return remotessh.PreviewServiceStatus{}, false, err
	}
	st, err := localPreviews.Start(key, func() (*remotessh.PreviewProcess, error) {
		return remotessh.StartPreviewProcess(canonical, command, port, localPreviewEnv(port))
	})
	st.Shell = shell
	return st, false, err
}

func (s *Server) handlePreviewServiceStatus(w http.ResponseWriter, r *http.Request) {
	st, remote, err := s.previewService(r.Context(), r, r.URL.Query().Get("project_id"), "status", "", 0)
	if err != nil {
		previewServiceError(w, err, remote)
		return
	}
	writeJSON(w, 200, map[string]any{"remote": remote, "service": st})
}

// handlePreviewServiceAction starts or stops the project's one preview
// service. Only an explicit UI request (authenticated + CSRF) reaches it;
// model tools have no route here.
func (s *Server) handlePreviewServiceAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		workspaceSelector
		ProjectID string `json:"project_id"`
		Action    string `json:"action"`
		Command   string `json:"command"`
		Port      int    `json:"port"`
	}
	if decode(r, &req) != nil || (req.Action != "start" && req.Action != "stop") {
		writeError(w, 400, "invalid preview service request")
		return
	}
	if err := req.attach(r); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	st, remote, err := s.previewService(r.Context(), r, req.ProjectID, req.Action, req.Command, req.Port)
	if err != nil {
		previewServiceError(w, err, remote)
		return
	}
	writeJSON(w, 200, map[string]any{"remote": remote, "service": st})
}

// handleRemotePorts lists TCP ports the SSH host listens on via loopback or a
// wildcard address, read from /proc by the helper (no command is run).
func (s *Server) handleRemotePorts(w http.ResponseWriter, r *http.Request) {
	p, remote := s.remoteFileProject(r, r.URL.Query().Get("project_id"))
	if !remote {
		writeError(w, 400, "listening ports are listed for remote SSH projects")
		return
	}
	if s.services.Remote == nil || s.services.Remote.Manager == nil {
		remoteError(w, remotessh.ErrOffline)
		return
	}
	id, _, err := s.services.Remote.Connection(p.Workspace.AuthorityID)
	if err != nil {
		remoteError(w, err)
		return
	}
	ports, err := s.services.Remote.Manager.ListeningPorts(r.Context(), id)
	if err != nil {
		previewServiceError(w, err, true)
		return
	}
	if ports == nil {
		ports = []remotessh.ListeningPort{}
	}
	writeJSON(w, 200, map[string]any{"ports": ports})
}

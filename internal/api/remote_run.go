package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ErrProviderDisclosure is returned before any remote process exists when the
// user has not approved sending the selected Provider configuration/credential
// to this SSH connection. Trusted-project permission never implies it.
var ErrProviderDisclosure = errors.New("Provider disclosure to this SSH host is not approved")

// remoteToolNames freezes the remote tool allowlist from the same role groups
// and Leader rule as the local extension. Plugins, MCP, Computer Use, catalog,
// compaction and BrowserPreview are never offered remotely.
func remoteToolNames(t *core.Task, emp *core.Employee, remoteOS string) []string {
	caps := emp.ToolCapabilities
	tools := []string{"todo_write", "ask_user", "memory_search", "memory_save", "memory_forget", "task_history", "skill_save", "skill_list", "skill_read"}
	if core.AllowsToolCapability(caps, "files") {
		tools = append(tools, "read", "write", "edit", "ls")
	}
	if core.AllowsToolCapability(caps, "shell") {
		if remoteOS == "windows" {
			tools = append(tools, "powershell")
		} else {
			tools = append(tools, "bash")
		}
	}
	if core.AllowsToolCapability(caps, "browser") {
		tools = append(tools, "Browser", "preview_file")
	}
	if emp.Role == "leader" && t.Mode == core.ModeLeader && t.ParentID == "" && core.AllowsToolCapability(caps, "planning") {
		tools = append(tools, "team_list", "delegate_tasks", "delegate_task", "task_result", "workflow_list", "workflow_run")
	}
	return tools
}

// hookFromEnv copies only allowlisted, nonsecret Run identifiers.
var remoteHookEnv = map[string]string{"BOTSTEAM_CACHE_KEY": "cache_key", "BOTSTEAM_SESSION_AFFINITY": "session_affinity", "BOTSTEAM_SERVICE_TIER": "service_tier", "BOTSTEAM_SERVICE_TIER_PROVIDER": "service_tier_provider", "BOTSTEAM_SERVICE_TIER_MODEL": "service_tier_model"}

// PrepareRemoteRun keeps Pi, model requests, credentials and history LOCAL.
// Only explicit root-confined file operations and approved commands cross SSH.
func (s *Server) PrepareRemoteRun(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID, bridgeURL string) (engine.RunSetup, error) {
	svc := s.services.Remote
	if svc == nil || !remoteProject(project) || s.services.Permissions == nil || bridgeURL == "" || s.services.ExtensionPath == "" {
		return engine.RunSetup{}, errors.New("remote tools unavailable; no local fallback")
	}
	target := project.Workspace
	connection, status, err := svc.Connection(target.AuthorityID)
	if err != nil {
		return engine.RunSetup{}, fmt.Errorf("SSH host for this project is not connected: %w", err)
	}
	if err = s.store.CheckRemoteAvailable(ctx, target.AuthorityID); err != nil {
		return engine.RunSetup{}, err
	}
	io, err := svc.Workspace(ctx, target)
	if err != nil {
		return engine.RunSetup{}, err
	}
	io.Close()
	nonce := make([]byte, 24)
	if _, err = rand.Read(nonce); err != nil {
		return engine.RunSetup{}, err
	}
	runNonce := hex.EncodeToString(nonce)
	ref := remotessh.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: connection, RemoteOS: target.OS, PathFlavor: target.PathFlavor, CanonicalRoot: target.CanonicalRoot, RootIdentity: target.RootIdentity}
	tools, err := svc.Manager.BindTools(connection, remotessh.ToolRunRequest{RunHandle: runID, RunNonce: runNonce, Workspace: ref})
	if err != nil {
		return engine.RunSetup{}, err
	}
	token, cleanup := s.services.Permissions.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: permissions.RemoteRootKey(target.AuthorityID, target.RootIdentity), ToolCapabilities: emp.ToolCapabilities})
	cwd := filepath.Join(s.services.DataDir, "ssh-agent-cwd", project.ID)
	if err = os.MkdirAll(cwd, 0700); err != nil {
		cleanup()
		_, _ = tools.Stop(context.Background())
		tools.Forget()
		return engine.RunSetup{}, err
	}
	st, err := os.Lstat(cwd)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0077 != 0 {
		cleanup()
		_, _ = tools.Stop(context.Background())
		tools.Forget()
		return engine.RunSetup{}, errors.New("private local SSH agent CWD required")
	}
	svc.mu.Lock()
	svc.localTools[runID] = tools
	svc.mu.Unlock()
	allowed, _ := json.Marshal(remoteToolNames(task, emp, target.OS))
	return engine.RunSetup{
		ExtensionPath: s.services.ExtensionPath, WorkDir: cwd,
		Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL, "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_SSH_TOOLS": string(allowed)},
		ClientFactory: func(cfg piruntime.Config, _ engine.RemoteSession) (*piruntime.Client, error) {
			cfg.WorkDir = cwd
			return piruntime.NewClient(cfg)
		},
		RemoteEpoch: fmt.Sprintf("%d:%s", status.Epoch, runNonce),
		CleanupProof: func(ctx context.Context) (json.RawMessage, error) {
			receipt, err := tools.Stop(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(receipt)
		},
		Cleanup: func() {
			cleanup()
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = tools.Stop(stop)
			done()
			tools.Forget()
			svc.mu.Lock()
			delete(svc.localTools, runID)
			svc.mu.Unlock()
		},
	}, nil
}

// remoteCallback is the ONLY local surface a remote Run can reach. It is bound to
// the real local Run (identity, role tools, root key) and dispatches in-process
// to the same authenticated runtime handlers as local Runs, never over HTTP.
func (s *Server) remoteCallback(ctx context.Context, run permissions.Run, ref remotessh.WorkspaceRef, epoch uint64, nonce, kind string, body json.RawMessage) (json.RawMessage, error) {
	if run.Context != nil && run.Context.Err() != nil {
		return nil, errors.New("Run is no longer active")
	}
	switch kind {
	case "remote-file":
		return s.remoteFileGrant(ctx, run, ref, epoch, nonce, body)
	case "authorize":
		var req struct {
			Tool string `json:"tool"`
		}
		if json.Unmarshal(body, &req) != nil || (req.Tool != "bash" && req.Tool != "powershell") {
			return nil, errors.New("remote authorization is only for the native Shell")
		}
		return s.dispatchRuntime(ctx, run, "authorize", body)
	case "tool":
		var req struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		}
		if json.Unmarshal(body, &req) != nil {
			return nil, errors.New("invalid tool callback")
		}
		switch req.Name {
		case "BrowserPreview", "plugin_call", "computer_screenshot", "computer_action", "context_compact":
			return nil, errors.New("tool unavailable for remote workspaces")
		case "preview_file":
			return s.remotePreviewRequest(ctx, run, req.Args)
		}
		return s.dispatchRuntime(ctx, run, "tool", body)
	case "release", "browser", "service-tier", "model-observation":
		return s.dispatchRuntime(ctx, run, kind, body)
	default:
		return nil, errors.New("remote callback kind forbidden")
	}
}

func (s *Server) dispatchRuntime(ctx context.Context, run permissions.Run, route string, body json.RawMessage) (json.RawMessage, error) {
	if len(body) > 128*1024 {
		return nil, errors.New("runtime callback too large")
	}
	request := httptest.NewRequest("POST", "/api/runtime/"+route, bytes.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	s.serveRuntime(recorder, request, run)
	result := recorder.Body.Bytes()
	if recorder.Code != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(result, &failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, fmt.Errorf("runtime request denied (%d)", recorder.Code)
	}
	if !json.Valid(result) {
		return nil, errors.New("invalid runtime response")
	}
	return append(json.RawMessage(nil), result...), nil
}

func remoteRelative(p string, allowRoot bool) (string, error) {
	if allowRoot && (p == "" || p == ".") {
		return ".", nil
	}
	if p == "" || len(p) > 4096 || strings.ContainsAny(p, "\\\x00\r\n:") || strings.HasPrefix(p, "/") || path.Clean(p) != p {
		return "", remotessh.ErrEscape
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." || part == "" {
			return "", remotessh.ErrEscape
		}
	}
	if blockedPath(p) {
		return "", errors.New("protected path")
	}
	return p, nil
}

// remoteFileGrant authorizes ONE exact file operation for this Run and returns a
// single-use, short-lived grant bound to Run/nonce/epoch/root and content hash.
func (s *Server) remoteFileGrant(ctx context.Context, run permissions.Run, ref remotessh.WorkspaceRef, epoch uint64, nonce string, body json.RawMessage) (json.RawMessage, error) {
	var req remotessh.FileGrantRequest
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || req.CallID == "" || len(req.CallID) > 128 {
		return nil, errors.New("invalid file grant request")
	}
	clean, err := remoteRelative(req.Path, req.Operation == "list")
	if err != nil {
		return nil, err
	}
	switch req.Operation {
	case "read":
		if !run.AllowsTool("read") {
			return nil, errors.New("file tools are disabled for this role")
		}
	case "list":
		if !run.AllowsTool("ls") {
			return nil, errors.New("file tools are disabled for this role")
		}
	case "apply":
		if !run.AllowsTool("write") {
			return nil, errors.New("file tools are disabled for this role")
		}
		if instructionFile(clean) {
			return nil, errors.New("runtime instruction files are immutable; user-managed changes apply to later runs")
		}
		if req.ExpectedVersion == "" || len(req.ContentSHA256) != 64 {
			return nil, remotessh.ErrVersionRequired
		}
		reason := fmt.Sprintf("write remote file (CAS from version %s); content SHA256 %s. Project permission settings apply; not an OS sandbox.", permissions.SafeText(req.ExpectedVersion, 80), req.ContentSHA256)
		if err = s.services.Permissions.Ask(ctx, run, "file_write", remoteResource(ref.CanonicalRoot, clean), reason); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("file operation forbidden")
	}
	id := make([]byte, 24)
	if _, err = rand.Read(id); err != nil {
		return nil, err
	}
	grant := remotessh.FileGrant{ID: hex.EncodeToString(id), RunHandle: run.RunID, RunNonce: nonce, Epoch: epoch, AuthorityID: ref.AuthorityID, RootIdentity: ref.RootIdentity, FileGrantRequest: req, ExpiresAt: time.Now().Add(45 * time.Second)}
	return json.Marshal(remotessh.FileGrantResponse{Grant: grant})
}

// remoteResource renders the exact remote target the user approves, in the
// host's native separator, like the absolute path shown for local writes.
func remoteResource(root, clean string) string {
	sep := "/"
	if strings.Contains(root, `\`) {
		sep = `\`
		clean = strings.ReplaceAll(clean, "/", `\`)
	}
	return strings.TrimRight(root, sep) + sep + clean
}

// remotePreviewRequest confirms the file exists on the remote root and records
// a preview request; the workbench then reads it through the helper (text only).
func (s *Server) remotePreviewRequest(ctx context.Context, run permissions.Run, raw json.RawMessage) (json.RawMessage, error) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return nil, errors.New("allowed relative project file required")
	}
	clean, err := remoteRelative(args.Path, false)
	if err != nil {
		return nil, err
	}
	project, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil || !remoteProject(project) {
		return nil, errors.New("run project is unavailable")
	}
	io, err := s.services.Remote.Workspace(ctx, project.Workspace)
	if err != nil {
		return nil, err
	}
	defer io.Close()
	dir, name := path.Split(clean)
	entries, err := io.List(ctx, strings.TrimSuffix(dir, "/"))
	if err != nil {
		return nil, err
	}
	found := false
	for _, entry := range entries {
		found = found || (!entry.Directory && entry.Name == name)
	}
	if !found {
		return nil, errors.New("preview file does not exist")
	}
	event, _ := json.Marshal(map[string]string{"path": clean})
	if _, err = s.store.RecordEvent(ctx, run.TaskID, run.RunID, "workspace_preview", string(event)); err != nil {
		return nil, errors.New("preview event failed")
	}
	return json.Marshal(map[string]any{"ok": true, "path": clean, "status": "preview_requested", "note": "Remote file exists; preview requested in the workbench (UTF-8 text/HTML/SVG only). This is not visual verification."})
}

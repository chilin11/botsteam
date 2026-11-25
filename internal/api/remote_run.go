package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// remoteToolNames freezes the remote tool allowlist from the same role groups
// and Leader rule as the local extension. Plugins, MCP, Computer Use, catalog,
// compaction and BrowserPreview are never offered remotely.
func remoteToolNames(t *core.Task, emp *core.Employee, remoteOS string) []string {
	caps := emp.ToolCapabilities
	tools := []string{"todo_write", "ask_user", "memory_search", "memory_save", "memory_forget", "task_history", "task_result", "skill_save", "skill_list", "skill_read", "GenerateImages"}
	if core.AllowsToolCapability(caps, "files") {
		tools = append(tools, "read", "write", "edit", "ls", "grep", "find")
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
		tools = append(tools, "team_list", "delegate_tasks", "delegate_task", "workflow_list", "workflow_run")
	}
	if t.ParentID == "" && t.Loop == nil { // same rule as core.LoopToolsAvailable; SSH projects have a workspace
		tools = append(tools, "loop_list", "loop_create", "loop_stop")
	}
	return tools
}

// hookFromEnv copies only allowlisted, nonsecret Run identifiers.
var remoteHookEnv = map[string]string{"BOTSTEAM_CACHE_KEY": "cache_key", "BOTSTEAM_SESSION_AFFINITY": "session_affinity"}

// PrepareRemoteRun keeps Pi, model requests, credentials and history LOCAL.
// Only explicit root-confined file operations and approved commands cross SSH.
func (s *Server) PrepareRemoteRun(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID, bridgeURL string) (engine.RunSetup, error) {
	svc := s.services.Remote
	if svc == nil || !remoteProject(project) || s.services.Permissions == nil || bridgeURL == "" || s.services.ExtensionPath == "" {
		return engine.RunSetup{}, errors.New("remote tools unavailable; no local fallback")
	}
	target := project.Workspace
	connection, status, err := svc.ensure(WithReconnect(ctx), target.AuthorityID)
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
	runNonce, err := newRunNonce()
	if err != nil {
		return engine.RunSetup{}, err
	}
	ref := remotessh.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: connection, RemoteOS: target.OS, PathFlavor: target.PathFlavor, CanonicalRoot: target.CanonicalRoot, RootIdentity: target.RootIdentity}
	tools, err := svc.Manager.BindTools(connection, remotessh.ToolRunRequest{RunHandle: runID, RunNonce: runNonce, Workspace: ref})
	if err != nil {
		return engine.RunSetup{}, err
	}
	fence := fmt.Sprintf("%d:%s", status.Epoch, runNonce)
	binding := &remoteToolBinding{runID: runID, authority: target.AuthorityID, ref: ref, tools: tools, fence: fence}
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
	svc.localTools[runID] = binding
	svc.mu.Unlock()
	allowed, _ := json.Marshal(remoteToolNames(task, emp, target.OS))
	return engine.RunSetup{
		ExtensionPath: s.services.ExtensionPath, WorkDir: cwd,
		Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL, "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_SSH_TOOLS": string(allowed)},
		ClientFactory: func(cfg piruntime.Config, _ engine.RemoteSession) (*piruntime.Client, error) {
			cfg.WorkDir = cwd
			return piruntime.NewClient(cfg)
		},
		RemoteEpoch: fence,
		// The fence moves only while the Run is live; CleanupProof closes the
		// binding first, so the engine settles exactly the proven session.
		RemoteFence: binding.Fence,
		CleanupProof: func(ctx context.Context) (json.RawMessage, error) {
			receipt, err := binding.close().Stop(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(receipt)
		},
		Cleanup: func() {
			cleanup()
			current := binding.close()
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = current.Stop(stop)
			done()
			current.Forget()
			svc.mu.Lock()
			delete(svc.localTools, runID)
			svc.mu.Unlock()
		},
	}, nil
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

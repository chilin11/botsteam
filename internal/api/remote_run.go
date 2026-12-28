package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/sshmcp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type remotePiCatalogKey struct{}

// remoteToolNames freezes the remote tool allowlist from the same role groups
// and Leader rule as the local extension. Plugins, MCP, Computer Use, catalog,
// compaction and BrowserPreview are never offered remotely.
func remoteToolNames(t *core.Task, emp *core.Employee, remoteOS string) []string {
	caps := emp.ToolCapabilities
	if t.Kind == core.TaskKindReview {
		run := permissions.Run{ReviewOnly: true, ToolCapabilities: caps}
		var allowed []string
		for _, name := range []string{"read", "ls", "find", "grep", "task_result", "task_history", "memory_list", "memory_search", "skill_list", "skill_read"} {
			if run.AllowsTool(name) {
				allowed = append(allowed, name)
			}
		}
		return allowed
	}
	tools := []string{"todo_write", "ask_user", "memory_list", "memory_search", "task_history", "task_result", "skill_list", "skill_read", "GenerateImages", "web_search", "web_fetch"}
	if !t.ReadOnly {
		tools = append(tools, "memory_save", "memory_forget", "skill_save")
	}
	if core.AllowsToolCapability(caps, "files") {
		if t.ReadOnly {
			tools = append(tools, "read", "ls", "grep", "find", "code_query", "read_batch", "code_context", "test_impact")
		} else {
			tools = append(tools, "read", "write", "edit", "ls", "grep", "find", "code_query", "read_batch", "code_context", "test_impact", "git_inspect", "apply_patch")
		}
	}
	// Only the POSIX SSH shell has a remote executor. Never activate native PowerShell.
	if !t.ReadOnly && remoteOS != "windows" && core.AllowsToolCapability(caps, "shell") {
		tools = append(tools, "bash")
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

// PrepareRemoteRun keeps Pi, model requests, credentials and history LOCAL.
// Only explicit root-confined file operations and approved commands cross SSH.
func (s *Server) PrepareRemoteRun(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID, bridgeURL string) (engine.RunSetup, error) {
	svc := s.services.Remote
	acp := emp.IsACPEmployee()
	if svc == nil || !remoteProject(project) || s.services.Permissions == nil || (!acp && (bridgeURL == "" || s.services.ExtensionPath == "")) {
		return engine.RunSetup{}, errors.New("remote tools unavailable; no local fallback")
	}
	if acp && !core.AllowsToolCapability(emp.ToolCapabilities, "files") && !core.AllowsToolCapability(emp.ToolCapabilities, "shell") {
		return engine.RunSetup{}, errors.New("SSH ACP requires the files or shell tool group")
	}
	reviewOnly := task.Kind == core.TaskKindReview
	readOnly := task.ReadOnly || reviewOnly
	if acp && readOnly && !core.AllowsToolCapability(emp.ToolCapabilities, "files") {
		return engine.RunSetup{}, errors.New("read-only SSH ACP requires the files tool group")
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
	var ownedPaths []string
	autoApprove := false
	if s.engine != nil {
		ownedPaths = s.engine.TaskOwnedPaths(ctx, task)
		autoApprove = s.engine.AutoApproveTask(ctx, task)
	}
	run := permissions.Run{RunID: runID, TaskID: task.ID, TaskTitle: task.Title, ProjectID: project.ID, EmployeeID: emp.ID, Root: permissions.RemoteRootKey(target.AuthorityID, target.RootIdentity), SSH: permissions.SSHWorkspace{AuthorityID: target.AuthorityID, RootIdentity: target.RootIdentity, CanonicalRoot: target.CanonicalRoot}, ToolCapabilities: emp.ToolCapabilities, OwnedPaths: ownedPaths, ReadOnly: readOnly, ReviewOnly: reviewOnly, AutoApprove: autoApprove}
	cwdDir := "ssh-agent-cwd"
	if acp {
		cwdDir = "ssh-acp-cwd"
	}
	cwd := filepath.Join(s.services.DataDir, cwdDir, project.ID)
	if err = os.MkdirAll(filepath.Dir(cwd), 0700); err == nil {
		err = remotessh.EnsurePrivateDirectory(cwd)
	}
	if err != nil {
		_, _ = tools.Stop(context.Background())
		tools.Forget()
		return engine.RunSetup{}, errors.New("private local SSH agent CWD required")
	}
	svc.mu.Lock()
	if svc.localTools[runID] != nil {
		svc.mu.Unlock()
		_, _ = tools.Stop(context.Background())
		tools.Forget()
		return engine.RunSetup{}, errors.New("SSH Run is already bound")
	}
	svc.localTools[runID] = binding
	svc.mu.Unlock()
	var socket, extension string
	var env map[string]string
	var catalog []string
	if !acp {
		catalog = remoteToolNames(task, emp, target.OS)
		ctx = context.WithValue(ctx, remotePiCatalogKey{}, catalog)
	}
	life, cancel := context.WithCancel(ctx)
	broker := s.services.Permissions
	token, unregister := broker.Register(life, run)
	var closeSocket func()
	var coordinator engine.RunSetup
	revoke := sync.OnceFunc(func() {
		cancel() // cancel broker waits and remote calls before joining callbacks
		if closeSocket != nil {
			closeSocket()
		}
		if coordinator.Cleanup != nil {
			coordinator.Cleanup()
		}
		unregister()
	})
	var ready atomic.Bool
	var activate func()
	if acp {
		activate = func() { ready.Store(true) }
		allow := sshmcp.Allow{Files: core.AllowsToolCapability(emp.ToolCapabilities, "files"), Shell: core.AllowsToolCapability(emp.ToolCapabilities, "shell"), ReadOnly: readOnly}
		socket, closeSocket, err = sshmcp.Host(life, allow, func(callCtx context.Context, name string, args json.RawMessage) (any, error) {
			if !ready.Load() {
				return nil, errors.New("SSH ACP Run not ready")
			}
			// Keep the broker token inside Go. Lookup supplies the frozen Run,
			// root, role capabilities and cancellation context for this socket.
			identity, err := broker.Lookup(token)
			if err != nil {
				return nil, err
			}
			return s.acpSSHTool(callCtx, identity, name, args)
		})
		if err == nil {
			coordinator, err = s.prepareACPTeamTools(life, task, project, emp, runID, ready.Load)
		}
		if err != nil {
			revoke()
			svc.mu.Lock()
			delete(svc.localTools, runID)
			svc.mu.Unlock()
			_, _ = tools.Stop(context.Background())
			tools.Forget()
			return engine.RunSetup{}, err
		}
	} else {
		allowed, _ := json.Marshal(catalog)
		extension = s.services.ExtensionPath
		env = map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL, "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_SSH_TOOLS": string(allowed), "BOTSTEAM_DEFER_TOOLS": "0"}
		if _, planning := engine.PlanningContext(ctx, ctx, task.ID, runID); !readOnly && !planning {
			env["BOTSTEAM_DEFER_TOOLS"] = "1"
		}
	}
	return engine.RunSetup{
		ExtensionPath: extension, WorkDir: cwd, Env: env,
		ACPCoordinatorSocket: coordinator.ACPCoordinatorSocket,
		ACPDeliverySocket:    coordinator.ACPDeliverySocket,
		ClientFactory: func(cfg piruntime.Config) (*piruntime.Client, error) {
			cfg.WorkDir = cwd
			if cfg.ACPCoordinatorSocket != coordinator.ACPCoordinatorSocket || cfg.ACPDeliverySocket != coordinator.ACPDeliverySocket {
				return nil, errors.New("coordinator socket does not match this SSH Run")
			}
			if acp {
				if socket == "" || cfg.TransportFactory == nil || !core.IsACPProvider(cfg.ProviderID) {
					return nil, errors.New("SSH ACP transport or binding missing; no local fallback")
				}
				cfg.ACPRemoteSocket = socket
				cfg.Env = nil // no Pi bridge, Run token, or extension capabilities
				if reviewOnly {
					cfg.Env = map[string]string{"BOTSTEAM_REVIEW_ONLY": "1", "BOTSTEAM_READ_ONLY": "1"}
				}
			}
			return piruntime.NewClient(cfg)
		},
		RemoteEpoch: fence,
		RemoteReady: activate,
		// The fence moves only while the Run is live; CleanupProof closes the
		// binding first, so the engine settles exactly the proven session.
		RemoteFence: binding.Fence,
		CleanupProof: func(ctx context.Context) (json.RawMessage, error) {
			if acp { // join all side effects before proving which fence was stopped
				revoke()
			}
			receipt, err := binding.close().Stop(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(receipt)
		},
		Cleanup: sync.OnceFunc(func() {
			revoke()
			current := binding.close()
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = current.Stop(stop)
			done()
			current.Forget()
			svc.mu.Lock()
			delete(svc.localTools, runID)
			svc.mu.Unlock()
		}),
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
	if permissions.ClassifyPath(clean) != permissions.PathNormal {
		return nil, errors.New("credential files require explicit read")
	}
	project, err := s.runtimeProject(ctx, run.ProjectID)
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

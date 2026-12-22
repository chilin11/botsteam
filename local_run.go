package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/permissions"
)

// runPreparer is the engine's PrepareRun hook: it registers a Run's permission
// scope and builds its runtime environment. The Engine is constructed with this
// hook and the api.Server needs that Engine, so both arrive late through
// atomic pointers that run() stores once each exists.
type runPreparer struct {
	baseURL       string // loopback backend URL
	extensionPath string // installed control-entry.ts
	broker        *permissions.Broker
	mcp           *mcpconfig.Manager
	engine        *atomic.Pointer[engine.Engine]
	api           *atomic.Pointer[api.Server]
}

// prepare routes a Run to the owner of its execution kind: SSH and local ACP
// Runs belong to api.Server, local Pi Runs are prepared here.
func (p *runPreparer) prepare(ctx context.Context, task *core.Task, project *core.Project, employee *core.Employee, runID string) (engine.RunSetup, error) {
	if project.Workspace.IsRemote() {
		srv := p.api.Load()
		if srv == nil {
			return engine.RunSetup{}, errors.New("remote runtime not ready")
		}
		return srv.PrepareRemoteRun(ctx, task, project, employee, runID, p.baseURL+"/api/runtime")
	}
	// Local ACP uses native tools. Never issue it a BotsTeam runtime token.
	if employee.IsACPEmployee() {
		return p.api.Load().PrepareLocalACPRun(ctx, task, project, employee, runID)
	}
	return p.prepareLocalPi(ctx, task, project, employee, runID)
}

func (p *runPreparer) prepareLocalPi(ctx context.Context, task *core.Task, project *core.Project, employee *core.Employee, runID string) (engine.RunSetup, error) {
	root, err := filepath.Abs(project.RootPath)
	if err != nil {
		return engine.RunSetup{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return engine.RunSetup{}, err
	}
	missing := engine.MissingWorkspace(ctx) // project.RootPath is then a private temporary CWD
	var snapshot json.RawMessage
	var servers []string
	// Directoryless chats (RootPath here is their private CWD) and missing
	// folders get no MCP at all, including global servers.
	directoryless := project.Mode == core.ModeDirect && project.DefaultEmployeeID != "" && project.ID == core.DirectorylessProjectID(project.DefaultEmployeeID)
	var limits struct {
		Tools map[string][]string `json:"botsteamAllowedTools"`
	}
	reviewOnly := task.Kind == core.TaskKindReview
	if missing == "" && !directoryless && !task.ReadOnly && !reviewOnly {
		if snapshot, servers, err = p.mcp.Snapshot(project.ID, root, "", 0); err != nil {
			return engine.RunSetup{}, err
		}
		if len(snapshot) > 0 {
			if err := json.Unmarshal(snapshot, &limits); err != nil {
				return engine.RunSetup{}, err
			}
		}
	}
	var ownedPaths []string
	autoApprove := false
	if eng := p.engine.Load(); eng != nil {
		ownedPaths = eng.TaskOwnedPaths(ctx, task)
		autoApprove = eng.AutoApproveTask(ctx, task)
	}
	// An explicit provider/model encoding declaration is the opt-in. Never
	// infer a tokenizer from model-name prefixes or a tool argument.
	_, managed := engine.PreparedExecution(ctx)
	_, planning := engine.PlanningContext(ctx, ctx, task.ID, runID)
	if !managed && !planning && !directoryless && missing == "" && !task.ReadOnly && !reviewOnly && root == project.RootPath && core.AllowsToolCapability(employee.ToolCapabilities, "files") && employee.ProviderID != "" && employee.ModelID != "" {
		var encodings map[string]map[string]string
		if raw := os.Getenv("BOTSTEAM_REPO_MAP_ENCODINGS"); raw != "" && json.Unmarshal([]byte(raw), &encodings) == nil {
			ctx = permissions.WithLocalPiRepoMap(ctx, root, encodings[employee.ProviderID][employee.ModelID])
		}
	}
	token, cleanup := p.broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, TaskTitle: task.Title, ProjectID: project.ID, EmployeeID: employee.ID, Root: root, MCPServers: servers, MCPAllowedTools: limits.Tools, ToolCapabilities: employee.ToolCapabilities, OwnedPaths: ownedPaths, ReadOnly: task.ReadOnly || reviewOnly, ReviewOnly: reviewOnly, AutoApprove: autoApprove, WorkspaceMissing: missing})
	if len(servers) > 0 {
		run, lookupErr := p.broker.Lookup(token)
		if lookupErr == nil {
			lookupErr = p.broker.Ask(ctx, run, "mcp_execute", "Connect MCP: "+strings.Join(servers, ", "), "Start/connect the explicitly enabled MCP servers. Stdio programs run as your OS account; HTTP servers use network access. Not an OS sandbox. Tool calls remain separately authorized.")
		}
		if lookupErr != nil {
			cleanup()
			return engine.RunSetup{}, lookupErr
		}
	}
	// BOTSTEAM_DEFER_TOOLS: declare only everyday tools; the rest load via tool_search.
	env := map[string]string{"BOTSTEAM_BRIDGE_URL": p.baseURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_CODE_QUERY": "0", "BOTSTEAM_DEFER_TOOLS": "1", "BOTSTEAM_REPO_MAP_ENABLED": "0"}
	if run, err := p.broker.Lookup(token); err == nil && run.AllowsTool("repo_map") {
		env["BOTSTEAM_REPO_MAP_ENABLED"] = "1"
	}
	if !directoryless && missing == "" && filepath.IsAbs(project.RootPath) {
		env["BOTSTEAM_CODE_QUERY"] = "1"
		if engine.LocalBashCommandJobsAvailable() {
			env["BOTSTEAM_MANAGED_BASH"] = "1"
		}
	}
	return engine.RunSetup{ExtensionPath: p.extensionPath, Env: env, MCPSnapshot: snapshot, Cleanup: cleanup}, nil
}

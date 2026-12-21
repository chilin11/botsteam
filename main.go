package main

import (
	"botsteam/internal/acp"
	"botsteam/internal/computeruse"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/plugins"
	"botsteam/internal/remotessh"

	"botsteam/internal/remoteaccess"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

//go:embed web/*
var embeddedWebFS embed.FS

//go:embed resources/extensions/control.ts resources/extensions/control-mcp.ts resources/extensions/control-command.ts
var controlExtension embed.FS

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

// Install the journal before constructing the Engine: NewEngine settles interrupted runs.
func openWorkbenchStore(path string) (*store.Store, error) {
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.InitTaskNotifications(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize task notifications: %w", err)
	}
	return db, nil
}

func run() error {
	if helper, err := acp.HelperMain(os.Args, os.Stdin, os.Stdout); helper {
		return err
	}
	browser := browserhost.NewFromEnv() // consume private host secret before any child can inherit it
	addrFlag := flag.String("addr", getEnvOrDefault("PORT", "0.0.0.0:8099"), "HTTP listen address (loopback or all interfaces)")
	dbFlag := flag.String("db", getEnvOrDefault("BOTSTEAM_DB", "botsteam.db"), "SQLite path (existing state is preserved)")
	piFlag := flag.String("pi", getEnvOrDefault("BOTSTEAM_PI_PATH", ""), "Standalone Pi executable")
	dataFlag := flag.String("data-dir", ".botsteam", "Private application data directory")
	agentFlag := flag.String("agent-dir", "", "Explicit read-only Pi config template; each run gets a private snapshot")
	importFlag := flag.String("import-provider", "", "Explicit source models.json to import, preserving unknown fields")
	workspaceFlag := flag.String("workspace", ".", "Initial project root")
	remoteAssetsFlag := flag.String("remote-assets", getEnvOrDefault("BOTSTEAM_REMOTE_ASSETS", ""), "Generated SSH helper assets directory (manifest.json)")
	concurrency := flag.Int("concurrency", getEnvIntOrDefault("BOTSTEAM_CONCURRENCY", 8, 1, 64), "Maximum concurrent model runs (Pi and ACP)")
	openFlag := flag.Bool("open", false, "Open authenticated workbench in browser")
	parentEOF := flag.Bool("shutdown-on-stdin-eof", false, "Desktop host only: drain workers when the private parent stdin pipe closes")
	memEmbedAddr := flag.String("memory-embedding-addr", os.Getenv("BOTSTEAM_MEMORY_EMBEDDING_ADDR"), "Optional numeric loopback address of a trusted offline E5 embedding service")
	memEmbedModel := flag.String("memory-embedding-model", os.Getenv("BOTSTEAM_MEMORY_EMBEDDING_MODEL"), "Optional alias of the local E5 embedding model")
	memEmbedMin := flag.Float64("memory-embedding-min-similarity", engine.DefaultMemorySemanticFloor, "Experimental semantic similarity floor; calibrate for the configured model")
	flag.Parse()
	memorySemantic, err := engine.NewLoopbackMemorySemantic(*memEmbedAddr, *memEmbedModel, *memEmbedMin)
	if err != nil {
		return err
	}
	var parentClosed <-chan struct{}
	if *parentEOF {
		parentClosed = parentShutdown(os.Stdin)
	}
	addr, err := listenAddress(*addrFlag)
	if err != nil {
		return err
	}
	dataDir, err := filepath.Abs(*dataFlag)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	if err = os.Chmod(dataDir, 0700); err != nil {
		return err
	}
	agentDir := *agentFlag
	if agentDir == "" {
		agentDir = filepath.Join(dataDir, "agent")
	}
	agentDir, err = filepath.Abs(agentDir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(agentDir, 0700); err != nil {
		return err
	}
	if *importFlag != "" {
		if err = piruntime.ImportProviders(*importFlag, agentDir); err != nil {
			return fmt.Errorf("provider import: %w", err)
		}
	}
	extensionPath, err := installControlExtension(dataDir)
	if err != nil {
		return err
	}
	dbPath, err := filepath.Abs(*dbFlag)
	if err != nil {
		return err
	}
	db, err := openWorkbenchStore(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	workspace, err := filepath.Abs(*workspaceFlag)
	if err != nil {
		return err
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return err
	}
	// Resolve the seeded relative root once, but never overwrite an existing selection.
	project, err := db.GetProject(context.Background(), "proj_botsteam")
	if err != nil {
		return err
	}
	if project != nil && project.RootPath == "." {
		project.RootPath = workspace
		if err = db.UpsertProject(context.Background(), project); err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	defer listener.Close()
	baseURL := localBackendURL(listener.Addr().(*net.TCPAddr))
	var eventEngine atomic.Pointer[engine.Engine]
	broker := permissions.New(2*time.Minute, func(request permissions.Request) {
		raw, _ := json.Marshal(request)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var err error
		if eng := eventEngine.Load(); eng != nil {
			err = eng.RecordHostEvent(ctx, request.TaskID, request.RunID, "permission_"+request.Status, string(raw))
		} else {
			_, err = db.RecordEvent(ctx, request.TaskID, request.RunID, "permission_"+request.Status, string(raw))
		}
		if err != nil {
			log.Printf("approval audit persistence failed: %v", err)
		}
	})
	if err = broker.LoadPolicies(filepath.Join(dataDir, "permissions.json"), db); err != nil {
		return fmt.Errorf("permission policies: %w", err)
	}
	bundledPlugins := ""
	if executable, exeErr := os.Executable(); exeErr == nil {
		bundledPlugins = filepath.Join(filepath.Dir(executable), "plugins")
		if installErr := plugins.InstallBundled(bundledPlugins, filepath.Join(dataDir, "plugins")); installErr != nil {
			log.Printf("bundled plugin installation skipped: %v", installErr)
		}
	} else {
		log.Printf("bundled plugin location unavailable: %v", exeErr)
	}
	pluginManager, err := plugins.New(filepath.Join(dataDir, "plugins"), broker)
	if err != nil {
		return err
	}
	if bundledPlugins != "" {
		// Labels bundled packages and enables the explicit update action; replaces nothing.
		if bundledErr := pluginManager.SetBundled(bundledPlugins); bundledErr != nil {
			log.Printf("bundled plugin index incomplete: %v", bundledErr)
		}
	}
	mcpManager, err := mcpconfig.New(filepath.Join(dataDir, "mcp.json"))
	if err != nil {
		return err
	}
	remoteAccess, err := remoteaccess.New(filepath.Join(dataDir, "remote-access.json"))
	if err != nil {
		log.Printf("remote UI access disabled: %v", err)
		remoteAccess = nil
	}
	// SSH fails closed on its own: an unsafe or unreadable trust store disables
	// remote workspaces (API answers 503) without taking local projects down.
	remote, err := newRemoteService(dataDir, *remoteAssetsFlag)
	if err != nil {
		log.Printf("remote SSH disabled: %v", err)
		remote = nil
	} else {
		defer remote.Manager.Close()
	}
	var apiServer atomic.Pointer[api.Server]
	piPath := *piFlag
	if piPath == "" {
		piPath = piruntime.ResolvePiPath()
	}
	if resolved, e := filepath.Abs(piPath); e == nil {
		if _, e = os.Stat(resolved); e == nil {
			piPath = resolved
		}
	}
	antigravity := acp.NewManager(dataDir) // official agy over ACP for single-Bot chats
	// Windows allows only the explicitly consented default account. On
	// macOS, require independent Keychain/vault identities as before.
	if runtime.GOOS != "windows" {
		antigravity.RequireIsolatedAccounts()
	}
	worktrees := worktree.NewManager(dataDir)
	eng := engine.NewEngine(db, engine.Options{ReviewChecks: os.Getenv("BOTSTEAM_REVIEW_CHECKS") == "1", ReviewProbe: func(ctx context.Context, t *core.Task, root string, visit func() error) error {
		return apiServer.Load().ReviewProbe(ctx, t, root, visit)
	}, Worktrees: worktrees, PreviewActive: api.ManagedPreviewActive, PiPath: piPath, AgentDir: agentDir, MaxConcurrentRuns: *concurrency, MemorySemantic: memorySemantic, SessionDir: filepath.Join(dataDir, "sessions"), ACPTransport: antigravity.Factory, ACPLocalAdmission: antigravity.LocalAdmission, ACPBrowserMode: func() string { return antigravity.BrowserPreference(browser.Available()) }, ACPRotateAccount: func(sessionDir, sessionID string, tried []string) (string, string, string, error) {
		r, err := antigravity.RotateAfterLimit(sessionDir, sessionID, tried)
		return r.FromID, r.From, r.To, err
	}, SSHMCPAvailable: antigravity.SSHMCPAvailable, RemoteWorkspace: func(ctx context.Context, w *core.WorkspaceRef) (remotessh.WorkspaceIO, error) {
		return remote.Workspace(api.WithReconnect(ctx), w)
	},
		OnRunCleanup: func(runID string) {
			if e := eventEngine.Load(); e != nil {
				if err := e.RevokeRunLogs(runID); err != nil {
					log.Printf("run log cleanup pending: %v", err)
				}
			}
		},
		PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, employee *core.Employee, runID string) (engine.RunSetup, error) {
			if project.Workspace.IsRemote() {
				srv := apiServer.Load()
				if srv == nil {
					return engine.RunSetup{}, errors.New("remote runtime not ready")
				}
				return srv.PrepareRemoteRun(ctx, task, project, employee, runID, baseURL+"/api/runtime")
			}
			// Local ACP uses native tools. Never issue it a BotsTeam runtime token.
			if employee.IsACPEmployee() {
				return apiServer.Load().PrepareLocalACPRun(ctx, task, project, employee, runID)
			}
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
				if snapshot, servers, err = mcpManager.Snapshot(project.ID, root, "", 0); err != nil {
					return engine.RunSetup{}, err
				}
				if len(snapshot) > 0 {
					if err := json.Unmarshal(snapshot, &limits); err != nil {
						return engine.RunSetup{}, err
					}
				}
			}
			var ownedPaths []string
			unattended := false
			if eng := eventEngine.Load(); eng != nil {
				ownedPaths = eng.TaskOwnedPaths(ctx, task)
				unattended = eng.UnattendedTask(ctx, task)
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
			token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, TaskTitle: task.Title, ProjectID: project.ID, EmployeeID: employee.ID, Root: root, MCPServers: servers, MCPAllowedTools: limits.Tools, ToolCapabilities: employee.ToolCapabilities, OwnedPaths: ownedPaths, ReadOnly: task.ReadOnly || reviewOnly, ReviewOnly: reviewOnly, Unattended: unattended, WorkspaceMissing: missing})
			if len(servers) > 0 {
				run, lookupErr := broker.Lookup(token)
				if lookupErr == nil {
					lookupErr = broker.Ask(ctx, run, "mcp_execute", "Connect MCP: "+strings.Join(servers, ", "), "Start/connect the explicitly enabled MCP servers. Stdio programs run as your OS account; HTTP servers use network access. Not an OS sandbox. Tool calls remain separately authorized.")
				}
				if lookupErr != nil {
					cleanup()
					return engine.RunSetup{}, lookupErr
				}
			}
			// BOTSTEAM_DEFER_TOOLS: declare only everyday tools; the rest load via tool_search.
			env := map[string]string{"BOTSTEAM_BRIDGE_URL": baseURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "BOTSTEAM_CODE_QUERY": "0", "BOTSTEAM_DEFER_TOOLS": "1", "BOTSTEAM_REPO_MAP_ENABLED": "0"}
			if run, err := broker.Lookup(token); err == nil && run.AllowsTool("repo_map") {
				env["BOTSTEAM_REPO_MAP_ENABLED"] = "1"
			}
			if !directoryless && missing == "" && filepath.IsAbs(project.RootPath) {
				env["BOTSTEAM_CODE_QUERY"] = "1"
				if engine.LocalBashCommandJobsAvailable() {
					env["BOTSTEAM_MANAGED_BASH"] = "1"
				}
			}
			return engine.RunSetup{ExtensionPath: extensionPath, Env: env, MCPSnapshot: snapshot, Cleanup: cleanup}, nil
		},
	})
	eventEngine.Store(eng)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := eng.Close(ctx); err != nil {
			log.Printf("task shutdown: %v", err)
		}
	}()
	webFS, err := fs.Sub(embeddedWebFS, "web")
	if err != nil {
		return err
	}
	srv := api.NewServer(db, eng, webFS, workspace)
	srv.ConfigureServices(api.Services{Worktrees: worktrees, Permissions: broker, Plugins: pluginManager, DataDir: dataDir, MCP: mcpManager, PiPath: piPath, ExtensionPath: extensionPath, Computer: computeruse.New(), Browser: browser, Remote: remote, RemoteAccess: remoteAccess, ListenAddr: addr, Antigravity: antigravity, AppBaseURL: baseURL, AppVersion: appVersion, AppBuild: appBuild})
	apiServer.Store(srv)
	// Quarantined SSH Runs reconnect and read their cleanup receipts in the background.
	reconcileCtx, stopReconcile := context.WithCancel(context.Background())
	defer stopReconcile()
	srv.StartRemoteReconciler(reconcileCtx)
	httpServer := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	serverError := make(chan error, 1)
	go func() { serverError <- httpServer.Serve(listener) }()
	loginURL := baseURL
	fmt.Printf("BotsTeam\nDesktop Workbench: %s\nWorkspace: %s\nPrivate data: %s\nPi: %s\n", loginURL, workspace, dataDir, piPath)
	fmt.Println("Desktop App is ready. Project permission policies apply; Pi agent executes natively.")
	if *openFlag {
		openBrowser(loginURL)
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-signalCtx.Done():
	case <-parentClosed:
	case err = <-serverError:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	// Keep the approval/runtime endpoints alive until workers have drained.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	taskErr := eng.Close(shutdownCtx)
	_ = api.StopPreviewServices(shutdownCtx) // user-started local dev servers end with the backend
	httpErr := httpServer.Shutdown(shutdownCtx)
	if taskErr != nil {
		return fmt.Errorf("tasks did not drain: %w", taskErr)
	}
	return httpErr
}

// Remote capabilities do not depend on the client's OS. Go SSH/SFTP is shared
// by macOS, Linux and Windows clients; the remote helper verifies native OS/arch.
// Native acceptance coverage is documented separately, not inferred from this map.
var supportedSSHTargets = map[string]bool{
	"linux/amd64:posix":  true,
	"linux/arm64:posix":  true,
	"darwin/arm64:posix": true,
}

func newRemoteService(dataDir, assets string) (*api.RemoteService, error) {
	dir := filepath.Join(dataDir, "ssh")
	if err := remotessh.EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	if assets == "" {
		if exe, err := os.Executable(); err == nil {
			assets = filepath.Join(filepath.Dir(exe), "remote") // Contents/Resources/remote in the app
		}
		if _, err := os.Stat(filepath.Join(assets, "manifest.json")); err != nil {
			assets = filepath.Join("resources", "remote", "generated")
		}
	}
	assets, _ = filepath.Abs(assets)
	supported := map[string]bool{}
	for k, v := range supportedSSHTargets {
		supported[k] = v
	}
	// Exact-cell overrides are only for explicit acceptance runs, never needed
	// by normal Linux VPS connections and never set by the desktop app.
	targets := map[string]string{}
	for _, cell := range strings.Split(os.Getenv("BOTSTEAM_SSH_ACCEPTANCE_TARGETS"), ",") {
		if cell = strings.TrimSpace(cell); cell != "" {
			targets[cell] = "acceptance-run-unvalidated"
		}
	}
	return api.NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts"), AssetsDir: assets, SupportedTargets: supported, ValidatedTargets: targets})
}

func listenAddress(addr string) (string, error) {
	if !strings.Contains(addr, ":") {
		addr = "0.0.0.0:" + addr
	}
	if strings.HasPrefix(addr, ":") {
		addr = "0.0.0.0" + addr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || (!ip.IsLoopback() && !ip.IsUnspecified()) {
		return "", errors.New("listen address must be loopback or all interfaces (0.0.0.0 or ::)")
	}
	return net.JoinHostPort(host, port), nil
}

// Model runtime callbacks and browser startup always use loopback, never the
// wildcard/LAN address or the remotely authenticated public entry point.
func localBackendURL(address *net.TCPAddr) string {
	ip := address.IP
	if ip.IsUnspecified() {
		if ip.To4() != nil {
			ip = net.IPv4(127, 0, 0, 1)
		} else {
			ip = net.IPv6loopback
		}
	}
	return "http://" + net.JoinHostPort(ip.String(), fmt.Sprint(address.Port))
}
func getEnvOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
func getEnvIntOrDefault(key string, fallback, minVal, maxVal int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return fallback
	}
	return n
}

// appVersion/appBuild are set at link time by the build scripts
// (-X main.appVersion=<package.json version> -X main.appBuild=<date·commit>).
// A plain `go build` reports "dev".
var (
	appVersion = "dev"
	appBuild   = ""
)

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err == nil {
		go cmd.Wait()
	}
}

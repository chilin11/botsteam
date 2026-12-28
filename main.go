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
	"botsteam/internal/keepawake"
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

// control.cjs is generated from control*.ts by scripts/build-control-extension.cjs.
//
//go:embed resources/extensions/control-entry.ts resources/extensions/control.cjs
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
	keepAwakeFlag := flag.Bool("keep-awake", os.Getenv("BOTSTEAM_KEEP_AWAKE") != "0", "macOS: do not idle to sleep while tasks are working")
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
	baseURL := backendOrigin(addr, listener.Addr().(*net.TCPAddr))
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
	preparer := &runPreparer{baseURL: baseURL, extensionPath: extensionPath, broker: broker, mcp: mcpManager, engine: &eventEngine, api: &apiServer}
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
		SideChat:   &engine.SideChatHost{Broker: broker, BridgeURL: baseURL + "/api/runtime", ExtensionPath: extensionPath, Connection: remote.Connection},
		PrepareRun: preparer.prepare,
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
	if keepawake.Supported && *keepAwakeFlag {
		go keepawake.Run(reconcileCtx, 10*time.Second, func() bool { return eng.Working(broker.PendingRuns()) }, keepawake.System)
	}
	requests, stopRequests := context.WithCancel(context.Background())
	defer stopRequests()
	httpServer := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second,
		BaseContext: func(net.Listener) context.Context { return requests },
	}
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
	stopReconcile()
	taskErr := eng.Close(shutdownCtx)
	srv.Close()
	// Shutdown waits for active handlers; the hidden renderer and mobile clients
	// can still be holding event streams and host polls open after workers stop.
	stopRequests()
	_ = api.StopPreviewServices(shutdownCtx) // user-started local dev servers end with the backend
	httpErr := httpServer.Shutdown(shutdownCtx)
	if taskErr != nil {
		return fmt.Errorf("tasks did not drain: %w", taskErr)
	}
	return httpErr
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

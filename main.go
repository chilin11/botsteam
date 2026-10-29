package main

import (
	"botsteam/internal/computeruse"
	"context"
	"embed"
	_ "embed"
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
	"botsteam/internal/store"
)

//go:embed web/*
var embeddedWebFS embed.FS

//go:embed resources/extensions/control.ts
var controlExtension []byte

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
func run() error {
	browser := browserhost.NewFromEnv() // consume private host secret before any child can inherit it
	addrFlag := flag.String("addr", getEnvOrDefault("PORT", "127.0.0.1:8099"), "Loopback HTTP address")
	dbFlag := flag.String("db", getEnvOrDefault("BOTSTEAM_DB", "botsteam.db"), "SQLite path (existing state is preserved)")
	piFlag := flag.String("pi", getEnvOrDefault("BOTSTEAM_PI_PATH", ""), "Standalone Pi executable")
	dataFlag := flag.String("data-dir", ".botsteam", "Private application data directory")
	agentFlag := flag.String("agent-dir", "", "Explicit read-only Pi config template; each run gets a private snapshot")
	importFlag := flag.String("import-provider", "", "Explicit source models.json to import, preserving unknown fields")
	workspaceFlag := flag.String("workspace", ".", "Initial project root")
	concurrency := flag.Int("concurrency", 4, "Maximum concurrent Pi runs")
	openFlag := flag.Bool("open", false, "Open authenticated workbench in browser")
	flag.Parse()
	addr, err := loopbackAddress(*addrFlag)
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
	extensionPath := filepath.Join(dataDir, "control.ts")
	if err = os.WriteFile(extensionPath, controlExtension, 0600); err != nil {
		return err
	}
	if err = os.Chmod(extensionPath, 0600); err != nil {
		return err
	}
	dbPath, err := filepath.Abs(*dbFlag)
	if err != nil {
		return err
	}
	db, err := store.Open(dbPath)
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
	baseURL := "http://" + listener.Addr().String()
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
	if err = broker.LoadPolicies(filepath.Join(dataDir, "permissions.json")); err != nil {
		return fmt.Errorf("permission policies: %w", err)
	}
	pluginManager, err := plugins.New(filepath.Join(dataDir, "plugins"), broker)
	if err != nil {
		return err
	}
	mcpManager, err := mcpconfig.New(filepath.Join(dataDir, "mcp.json"))
	if err != nil {
		return err
	}
	piPath := *piFlag
	if piPath == "" {
		piPath = piruntime.ResolvePiPath()
	}
	if resolved, e := filepath.Abs(piPath); e == nil {
		if _, e = os.Stat(resolved); e == nil {
			piPath = resolved
		}
	}
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agentDir, MaxConcurrentRuns: *concurrency, SessionDir: filepath.Join(dataDir, "sessions"),
		PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, employee *core.Employee, runID string) (engine.RunSetup, error) {
			root, err := filepath.Abs(project.RootPath)
			if err != nil {
				return engine.RunSetup{}, err
			}
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				return engine.RunSetup{}, err
			}
			snapshot, servers, err := mcpManager.Snapshot(project.ID, root, "", 0)
			if err != nil {
				return engine.RunSetup{}, err
			}
			token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: employee.ID, Root: root, MCPServers: servers, ToolCapabilities: employee.ToolCapabilities})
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
			return engine.RunSetup{ExtensionPath: extensionPath, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": baseURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token}, MCPSnapshot: snapshot, Cleanup: cleanup}, nil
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
	srv.ConfigureServices(api.Services{Permissions: broker, Plugins: pluginManager, DataDir: dataDir, MCP: mcpManager, PiPath: piPath, ExtensionPath: extensionPath, Computer: computeruse.New(), Browser: browser})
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
	case err = <-serverError:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	// Keep the approval/runtime endpoints alive until workers have drained.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	taskErr := eng.Close(shutdownCtx)
	httpErr := httpServer.Shutdown(shutdownCtx)
	if taskErr != nil {
		return fmt.Errorf("tasks did not drain: %w", taskErr)
	}
	return httpErr
}
func loopbackAddress(addr string) (string, error) {
	if !strings.Contains(addr, ":") {
		addr = "127.0.0.1:" + addr
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("only loopback listen addresses are supported")
	}
	return net.JoinHostPort(host, port), nil
}
func getEnvOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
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

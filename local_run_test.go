package main

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestPrepareLocalPiRunScope(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mcp, err := mcpconfig.New(filepath.Join(t.TempDir(), "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mcp.Save("proj_a", 0, []mcpconfig.Server{{ID: "fixture", Type: "stdio", Command: "never-started", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	// No policy grants mcp_execute, so an MCP connection approval expires quickly.
	broker := permissions.New(50*time.Millisecond, nil)
	p := &runPreparer{baseURL: "http://127.0.0.1:1", extensionPath: "/ext/control.ts", broker: broker, mcp: mcp, engine: new(atomic.Pointer[engine.Engine]), api: new(atomic.Pointer[api.Server])}
	employee := &core.Employee{ID: "bot_a"}
	project := &core.Project{ID: "proj_a", RootPath: root}
	directoryless := &core.Project{ID: core.DirectorylessProjectID("bot_a"), Mode: core.ModeDirect, DefaultEmployeeID: "bot_a", RootPath: root}
	missing := engine.WithMissingWorkspace(context.Background(), "/gone")

	for _, tc := range []struct {
		name               string
		ctx                context.Context
		project            *core.Project
		task               *core.Task
		readOnly, review   bool
		missing, codeQuery string
	}{
		{"read-only", context.Background(), project, &core.Task{ID: "t", ReadOnly: true}, true, false, "", "1"},
		{"review", context.Background(), project, &core.Task{ID: "t", Kind: core.TaskKindReview}, true, true, "", "1"},
		{"directoryless", context.Background(), directoryless, &core.Task{ID: "t"}, false, false, "", "0"},
		{"missing folder", missing, project, &core.Task{ID: "t"}, false, false, "/gone", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup, err := p.prepare(tc.ctx, tc.task, tc.project, employee, "run_1")
			if err != nil {
				t.Fatal(err)
			}
			if len(setup.MCPSnapshot) != 0 || setup.ExtensionPath != p.extensionPath || setup.Env["BOTSTEAM_BRIDGE_URL"] != "http://127.0.0.1:1/api/runtime" || setup.Env["BOTSTEAM_CODE_QUERY"] != tc.codeQuery {
				t.Fatalf("setup: %+v", setup)
			}
			token := setup.Env["BOTSTEAM_RUN_TOKEN"]
			run, err := broker.Lookup(token)
			if err != nil {
				t.Fatal(err)
			}
			if run.Root != root || run.ReadOnly != tc.readOnly || run.ReviewOnly != tc.review || run.WorkspaceMissing != tc.missing || len(run.MCPServers) != 0 {
				t.Fatalf("registered run: %+v", run)
			}
			setup.Cleanup()
			if _, err = broker.Lookup(token); err == nil {
				t.Fatal("cleanup left the run token valid")
			}
		})
	}

	// A writable project Run takes the MCP snapshot and must be approved to connect.
	if _, err = p.prepare(context.Background(), &core.Task{ID: "t"}, project, employee, "run_2"); err == nil {
		t.Fatal("unapproved MCP connection was admitted")
	}
	if pending := broker.PendingRuns(); len(pending) != 0 {
		t.Fatalf("denied run stayed registered: %v", pending)
	}

	// Persist work is registered as automatic, so the same connection just starts.
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := engine.NewEngine(db, engine.Options{PiPath: "/nonexistent/never-start"})
	defer eng.Close(context.Background())
	p.engine.Store(eng)
	if _, err = p.prepare(context.Background(), &core.Task{ID: "t", ProjectID: "proj_a", Persist: true}, project, employee, "run_3"); err != nil {
		t.Fatal("Persist waited for an MCP approval:", err)
	}
	if _, err = p.prepare(context.Background(), &core.Task{ID: "t", ProjectID: "proj_a"}, project, employee, "run_4"); err == nil {
		t.Fatal("ordinary chat became automatic")
	}
}

func TestPrepareRemoteRunWaitsForServer(t *testing.T) {
	p := &runPreparer{engine: new(atomic.Pointer[engine.Engine]), api: new(atomic.Pointer[api.Server])}
	project := &core.Project{ID: "proj_ssh", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH}}
	if _, err := p.prepare(context.Background(), &core.Task{ID: "t"}, project, &core.Employee{ID: "bot_a"}, "run_1"); err == nil || err.Error() != "remote runtime not ready" {
		t.Fatalf("remote run before server start: %v", err)
	}
}

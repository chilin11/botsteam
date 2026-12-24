package api_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

func TestHostShellBindingAndInactiveRun(t *testing.T) {
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	p := &core.Project{ID: "proj_botsteam", RootPath: t.TempDir(), Mode: core.ModeLeader}
	emp := &core.Employee{ID: "bot_frontend", ProviderID: core.ACPProviderID, ToolCapabilities: []string{"shell"}}
	task := &core.Task{ID: "solo", ProjectID: p.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect}
	check := func(want bool) {
		t.Helper()
		setup, err := srv.PrepareLocalACPRun(t.Context(), task, p, emp, "run-1")
		if err != nil {
			t.Fatal(err)
		}
		if setup.Cleanup != nil {
			defer setup.Cleanup()
		}
		socket := setup.ACPHostShellSocket
		if (socket != "") != want {
			t.Fatalf("bound=%t, want %t", socket != "", want)
		}
		if !want {
			return
		}
		var out bytes.Buffer
		req := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"HostShell","arguments":{"command":"pwd"}}}
`)
		if err := sshmcp.RelayEndpoint(socket, sshmcp.HostShellServerName, req, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"name":"HostShell"`) || !strings.Contains(out.String(), "no longer active") || len(broker.List(p.ID)) != 0 {
			t.Fatal(out.String())
		}
		setup.Cleanup()
		if _, err := os.Stat(socket); !os.IsNotExist(err) {
			t.Fatal("socket survived cleanup")
		}
	}
	check(runtime.GOOS == "darwin")
	task.ReadOnly = true
	check(false)
	task.ReadOnly = false
	emp.ToolCapabilities = []string{"files"}
	check(false)
	emp.ToolCapabilities = nil
	p.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH}
	check(false)
	p.Workspace = nil
	p.RootPath = filepath.Join(p.RootPath, "absent")
	check(false)
	p.RootPath = ""
	check(false)
}

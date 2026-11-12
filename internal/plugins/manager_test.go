package plugins_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/plugins"
)

func TestPlugins_DiscoveryAndExecution(t *testing.T) {
	root := t.TempDir()
	broker := permissions.New(2*time.Second, nil)

	// Create a dummy plugin directory
	pluginDir := filepath.Join(root, "test-tool")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}

	manifest := map[string]any{
		"protocol":     plugins.ProtocolVersion,
		"id":           "test-tool",
		"name":         "Test Tool",
		"version":      "1.0.0",
		"description":  "A local test tool",
		"command":      "run",
		"args":         []string{"-test.run=^TestPluginNativeHelper$", "--", "botsteam-plugin-helper"},
		"capabilities": []string{"file_read"},
		"tools": []map[string]any{
			{"name": "echo", "description": "Echo input data"},
		},
	}
	if runtime.GOOS == "windows" {
		manifest["command"] = "run.exe"
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), raw, 0644); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, manifest["command"].(string)), executable, 0700); err != nil {
		t.Fatal(err)
	}

	mgr, err := plugins.New(root, broker)
	if err != nil {
		t.Fatalf("plugins.New: %v", err)
	}

	list := mgr.List()
	if len(list) != 1 || list[0].ID != "test-tool" {
		t.Fatalf("expected 1 discovered plugin, got %+v", list)
	}
	if list[0].Enabled {
		t.Fatalf("plugin should not be enabled by default")
	}

	// Enable plugin
	if err := mgr.Enable("test-tool", true); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	// Verify catalog
	catalog, err := mgr.Catalog("")
	if err != nil || len(catalog.Plugins) != 1 || catalog.Plugins[0].ID != "test-tool" {
		t.Fatalf("expected 1 enabled plugin in catalog, got %+v (%v)", catalog, err)
	}

	// Execute tool with registered run and approval
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	run := permissions.Run{
		RunID:      "run_1",
		TaskID:     "task_1",
		ProjectID:  "proj_1",
		EmployeeID: "bot_backend",
		Root:       root,
	}
	_, runCleanup := broker.Register(ctx, run)
	defer runCleanup()

	callDone := make(chan struct{})
	var callRes json.RawMessage
	var callErr error

	go func() {
		defer close(callDone)
		callRes, callErr = mgr.Call(ctx, run, "call_123", "test-tool", "echo", json.RawMessage(`{"hello":"world"}`))
	}()

	// Broker should receive permission requests
	go func() {
		for {
			select {
			case <-callDone:
				return
			default:
				reqs := broker.List("proj_1")
				for _, req := range reqs {
					if req.Status == "pending" {
						_ = broker.Resolve(req.ID, true)
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()

	select {
	case <-callDone:
		if callErr != nil {
			t.Fatalf("plugin call failed: %v", callErr)
		}
		if string(callRes) != `{"echoed":true}` {
			t.Fatalf("unexpected call result: %s", string(callRes))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("plugin call timed out")
	}
}

// Reuse the native Go test executable, not a Unix-only shell fixture.
func TestPluginNativeHelper(t *testing.T) {
	if os.Args[len(os.Args)-1] != "botsteam-plugin-helper" {
		return
	}
	var request struct {
		CallID string `json:"call_id"`
	}
	if json.NewDecoder(os.Stdin).Decode(&request) != nil {
		os.Exit(2)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "call_id": request.CallID, "result": map[string]bool{"echoed": true}})
	os.Exit(0)
}

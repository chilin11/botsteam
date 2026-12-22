package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/plugins"
)

// Real subprocesses, no user settings, network provider, database or SSH access.
func TestDualProtocolExamplesIntegration(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(t.TempDir(), "plugins")
	build := exec.Command("go", "run", "./cmd/plugin-assets", "-out", stage)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build examples: %v: %s", err, out)
	}
	installed := filepath.Join(t.TempDir(), "installed")
	if err := plugins.InstallBundled(stage, installed); err != nil {
		t.Fatal(err)
	}
	requests := make(chan permissions.Request, 8)
	broker := permissions.New(5*time.Second, func(req permissions.Request) {
		if req.Status == "pending" {
			requests <- req
		}
	})
	manager, err := plugins.New(installed, broker)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := manager.Catalog("")
	if err != nil || len(manager.List()) != 5 || len(catalog.Plugins) != 0 {
		t.Fatal("expected three official plugins and two examples, all disabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	run := permissions.Run{RunID: "run_example", TaskID: "task_example", ProjectID: "project_example", EmployeeID: "bot_example", Root: t.TempDir()}
	_, cleanup := broker.Register(ctx, run)
	defer cleanup()
	for _, call := range []struct{ id, tool, args, expected string }{
		{"example-text", "stats", `{"text":"a b"}`, `"words":2`},
		{"example-json", "format", `{"text":"{\"n\":9007199254740993}","indent":0}`, `9007199254740993`},
	} {
		if _, err := manager.Call(ctx, run, "disabled", call.id, call.tool, json.RawMessage(call.args)); err == nil {
			t.Fatal("disabled example executed")
		}
		if err := manager.Enable(call.id, true); err != nil {
			t.Fatal(err)
		}
		type reply struct {
			value json.RawMessage
			err   error
		}
		done := make(chan reply, 1)
		go func() {
			value, err := manager.Call(ctx, run, "call_"+call.id, call.id, call.tool, json.RawMessage(call.args))
			done <- reply{value, err}
		}()
		approved := false
	wait:
		for {
			select {
			case req := <-requests:
				if req.Capability != "plugin_execute" {
					t.Fatal("unexpected capability", req.Capability)
				}
				if err := broker.Resolve(req.ID, true); err != nil {
					t.Fatal(err)
				}
				approved = true
			case got := <-done:
				if got.err != nil || !approved || !bytes.Contains(got.value, []byte(call.expected)) {
					t.Fatalf("native call: %s %v approved=%t", got.value, got.err, approved)
				}
				break wait
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	command := "sample-plugin"
	if runtime.GOOS == "windows" {
		command += ".exe"
	}
	binary := filepath.Join(installed, "example-text", command)
	wire := exec.CommandContext(ctx, binary, "--mcp")
	wire.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"json_format","arguments":{"text":"{\"ok\":true}","indent":0}}}` + "\n")
	out, err := wire.Output()
	if err != nil || !bytes.Contains(out, []byte(`structuredContent`)) || !bytes.Contains(out, []byte(`\"ok\":true`)) {
		t.Fatalf("MCP subprocess: %s %v", out, err)
	}
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Log("Native + standard MCP calls verified; set BOTSTEAM_PI_PATH for real Pi discovery")
		return
	}
	snapshot, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"examples": map[string]any{"type": "stdio", "command": binary, "args": []string{"--mcp"}, "enabled": true, "exposure": "direct", "timeout": 5}}})
	result, err := piruntime.ProbeMCP(ctx, pi, filepath.Join(root, "resources/extensions/control-entry.ts"), snapshot)
	if err != nil || len(result.Servers) != 1 || result.Servers[0].State != "connected" || len(result.Servers[0].Tools) != 2 {
		t.Fatalf("real Pi MCP discovery: %+v %v", result, err)
	}
	t.Logf("real Pi discovered %v", result.Servers[0].Tools)
}

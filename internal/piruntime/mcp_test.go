//go:build linux || darwin

// Native MCP fixture verifies Unix process groups and deliberately uses /bin/sh.
package piruntime_test

import (
	"botsteam/internal/piruntime"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMCPStdioFixture(t *testing.T) {
	if os.Getenv("MCP_FIXTURE") != "1" {
		return
	}
	signal.Ignore(syscall.SIGTERM)
	child := exec.Command("/bin/sh", "-c", "trap '' TERM; while :; do sleep 1; done")
	if child.Start() != nil {
		os.Exit(4)
	}
	_ = os.WriteFile(os.Getenv("MCP_RECORD"), []byte(fmt.Sprintf("%d %d %d %t", os.Getpid(), syscall.Getpgrp(), child.Process.Pid, os.Getenv("BOTSTEAM_RUN_TOKEN") != "")), 0600)
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(scanner.Bytes(), &req)
		if req.ID == nil {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "fixture", "version": "1"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "Local fixture echo", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}}
		case "tools/call":
			_ = os.WriteFile(os.Getenv("MCP_RECORD")+".called", []byte("unexpected"), 0600)
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "echo"}}}
		default:
			result = map[string]any{}
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		fmt.Println(string(raw))
	}
	for {
		time.Sleep(time.Hour)
	} // intentionally stubborn; Go must kill this task group
}

func TestNativeMCPCatalogAndDiscovery(t *testing.T) {
	pi := piruntime.ResolvePiPath()
	if _, err := os.Stat(pi); err != nil {
		t.Skip("standalone Pi unavailable")
	}
	extension, err := filepath.Abs("../../resources/extensions/control.ts")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	models, err := piruntime.ReadNativeCatalog(ctx, pi, extension)
	if err != nil || len(models) == 0 {
		t.Fatalf("native catalog: %d %v", len(models), err)
	}
	t.Logf("native built-in models: %d; exact gpt-6.1-sol metadata: %+v", len(models), piruntime.NativeCapacity(models, "gpt-6.1-sol"))
	binary, _ := os.Executable()
	record := filepath.Join(t.TempDir(), "processes")
	snapshot, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"local_fixture": map[string]any{"type": "stdio", "command": binary, "args": []string{"-test.run=^TestMCPStdioFixture$"}, "cwd": t.TempDir(), "env": map[string]string{"MCP_FIXTURE": "1", "MCP_RECORD": record}, "enabled": true, "exposure": "direct", "timeout": 3}}, "autoEnableCodemode": false})
	result, err := piruntime.ProbeMCP(ctx, pi, extension, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Servers) != 1 || result.Servers[0].State != "connected" || strings.Join(result.Servers[0].Tools, ",") != "echo" {
		t.Fatalf("native stdio discovery: %+v", result)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var pid, pgid, descendant int
	var leaked bool
	_, _ = fmt.Sscanf(string(raw), "%d %d %d %t", &pid, &pgid, &descendant, &leaked)
	if pid == pgid || leaked {
		t.Fatalf("detached MCP group or runtime token leak: %s", raw)
	}
	for _, p := range []int{pid, descendant} {
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if syscall.Kill(p, 0) != nil {
				break
			}
			state, _ := exec.Command("/bin/ps", "-o", "stat=", "-p", fmt.Sprint(p)).Output()
			if strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("MCP descendant %d still alive after probe cleanup", p)
			}
		}
	}
	if _, err := os.Stat(record + ".called"); !os.IsNotExist(err) {
		t.Fatal("discovery invoked an MCP tool")
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(202)
			return
		}
		var data any
		switch req.Method {
		case "initialize":
			data = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "http-fixture", "version": "1"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			data = map[string]any{"tools": []any{map[string]any{"name": "http_echo", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			calls++
			data = map[string]any{}
		default:
			data = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": data})
	}))
	defer server.Close()
	snapshot, _ = json.Marshal(map[string]any{"mcpServers": map[string]any{"http_fixture": map[string]any{"type": "http", "url": server.URL, "enabled": true, "exposure": "direct", "timeout": 3}}})
	result, err = piruntime.ProbeMCP(ctx, pi, extension, snapshot)
	if err != nil || len(result.Servers) != 1 || result.Servers[0].State != "connected" || calls != 0 {
		t.Fatalf("native HTTP discovery: %+v, calls %d, %v", result, calls, err)
	}
}

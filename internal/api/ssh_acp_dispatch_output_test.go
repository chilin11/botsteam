//go:build linux || darwin

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/sshmcp"
)

// Use the normal SSH consent/binding and the real loopback helper for both
// consumers. Relay the ACP response over its private socket and decode what
// the model sees, not just the in-memory ShellResult.
func TestSSHCommandOutputNativeAndACP(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const command = "printf 'BEGIN>'; cat build-log; printf '<ERROR' >&2; exit 7"
	log := strings.Repeat("界😀log\n", 20000)
	if err := os.WriteFile(filepath.Join(f.remoteRoot, "build-log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	var broker *permissions.Broker
	broker = permissions.New(3*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			if err := broker.Resolve(r.ID, r.Resource == command && r.Capability == "shell"); err != nil {
				t.Error(err)
			}
		}
	})
	srv := NewServer(f.db, nil, nil, f.remoteRoot)
	srv.ConfigureServices(Services{Remote: f.svc, DataDir: t.TempDir(), Permissions: broker, ExtensionPath: "unused"})
	emp, err := f.db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ToolCapabilities = []string{"shell"}
	emp.ProviderID = "fixture"
	task := &core.Task{ID: "task-output", ProjectID: f.project.ID, AssignedEmployeeID: emp.ID}
	setup, err := srv.PrepareRemoteRun(ctx, task, f.project, emp, "run-output", "unused")
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Cleanup()
	run, err := broker.Lookup(setup.Env["BOTSTEAM_RUN_TOKEN"])
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"command": command}
	req, _ := json.Marshal(map[string]any{"name": "bash", "call_id": "native", "args": args})
	w := httptest.NewRecorder()
	srv.serveSSHTool(ctx, w, httptest.NewRequest("POST", "/", bytes.NewReader(req)), run)
	var native remotessh.ShellResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &native) != nil {
		t.Fatalf("native command response %d", w.Code)
	}
	h, tail, ok := strings.Cut(native.Output, fmt.Sprintf("\n[... %d bytes omitted ...]\n", native.OmittedBytes))
	full := "BEGIN>" + log + "<ERROR"
	if !ok || !native.Done || !native.Truncated || native.ExitCode != 7 || native.Cleanup != "confirmed" || !strings.HasPrefix(h, "BEGIN>") || !strings.HasSuffix(tail, "<ERROR") || !strings.HasPrefix(full, h) || !strings.HasSuffix(full, tail) || int64(len(full)-len(h)-len(tail)) != native.OmittedBytes || len(native.Output) > 128<<10 {
		t.Fatal("native lost command boundaries, status, or omission count")
	}
	socket, closeHost, err := sshmcp.Host(ctx, sshmcp.Allow{Shell: true}, func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		return srv.acpSSHTool(ctx, run, name, args)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeHost()
	call, _ := json.Marshal(map[string]any{"id": 1, "jsonrpc": "2.0", "method": "tools/call", "params": map[string]any{"name": "ssh_command", "arguments": args}})
	var wire bytes.Buffer
	if err := sshmcp.Relay(socket, bytes.NewReader(append(call, '\n')), &wire); err != nil {
		t.Fatal(err)
	}
	var res struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	var acp remotessh.ShellResult
	if json.Unmarshal(wire.Bytes(), &res) != nil || !res.Result.IsError || len(res.Result.Content) != 1 || json.Unmarshal([]byte(res.Result.Content[0].Text), &acp) != nil || acp != native {
		t.Fatal("MCP did not preserve native non-zero command output and omission metadata")
	}
}

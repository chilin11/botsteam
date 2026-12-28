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

func TestSSHReadLinesAndShellLogLoopback(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx := t.Context()
	var broker *permissions.Broker
	broker = permissions.New(3*time.Second, func(req permissions.Request) {
		if req.Status == "pending" {
			if err := broker.Resolve(req.ID, req.Capability == "shell" && req.Resource == "cat build-log"); err != nil {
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
	emp.ToolCapabilities = []string{"shell", "files"}
	emp.ProviderID = "fixture"
	task := &core.Task{ID: "task-shell-log", Title: "shell log", Mode: core.ModeDirect, ProjectID: f.project.ID, AssignedEmployeeID: emp.ID}
	if err = f.db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = f.db.UpdateTaskStatus(ctx, task.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err = f.db.CreateRun(ctx, &core.Run{ID: "run-log", TaskID: task.ID, EmployeeID: emp.ID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	setup, err := srv.PrepareRemoteRun(ctx, task, f.project, emp, "run-log", "unused")
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Cleanup()
	token := setup.Env["BOTSTEAM_RUN_TOKEN"]
	run, err := broker.Lookup(token)
	if err != nil {
		t.Fatal(err)
	}
	post := func(name, id string, args map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"name": name, "call_id": id, "args": args})
		req := httptest.NewRequest("POST", "/", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.serveSSHTool(ctx, w, req, run)
		return w
	}
	text := "first\n界😀\r\n" + strings.Repeat("progress\n", 2700) + "AssertionError: middle\n" + strings.Repeat("progress\n", 1700)
	if err = os.WriteFile(filepath.Join(f.remoteRoot, "build-log"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	_, release := broker.Register(ctx, permissions.Run{RunID: "peer", TaskID: "PRIVATE", ProjectID: run.ProjectID, Root: run.Root, SSH: run.SSH, OwnedPaths: []string{"build-log"}})
	defer release()
	w := post("read", "lines", map[string]any{"path": "build-log", "offset": 2, "limit": 1})
	var lines remotessh.LinePage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &lines) != nil || lines.Content != "界😀\r" || lines.Offset != 2 || lines.TotalLines != 4404 || !lines.Truncated {
		t.Fatalf("read page: %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"concurrent_edit_warning":"teammate_scope"`) || strings.Contains(w.Body.String(), "PRIVATE") {
		t.Fatal("missing or unsafe SSH warning")
	}
	batch := callRuntimeEndpoint(t, srv, token, "/api/runtime/tool", map[string]any{"name": "read_batch", "call_id": "batch-read", "args": map[string]any{"files": []any{map[string]any{"path": "build-log", "ranges": [][]int{{2, 2}}}}}})
	if batch.Code != 200 || !strings.Contains(batch.Body.String(), `"write_conflict":"teammate_scope"`) || strings.Contains(batch.Body.String(), "PRIVATE") {
		t.Fatalf("SSH batch: %d %.300s", batch.Code, batch.Body.String())
	}
	release()
	if row := post("read", "after", map[string]any{"path": "build-log", "limit": 1}); row.Code != 200 || strings.Contains(row.Body.String(), "concurrent_edit_warning") {
		t.Fatal("expired SSH warning")
	}
	w = post("bash", "build", map[string]any{"command": "cat build-log"})
	var result remotessh.ShellResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Summary.LogRef == "" || !strings.Contains(result.Summary.Output, "AssertionError") {
		t.Fatalf("missing log: %d", w.Code)
	}
	args := map[string]any{"path": result.Summary.LogRef, "pattern": "AssertionError"}
	if w = post("grep", "lookup", args); w.Code != 200 || !strings.Contains(w.Body.String(), `"line":2703`) {
		t.Fatalf("lookup: %d", w.Code)
	}
	if w = post("find", "forbidden", args); w.Code != 403 {
		t.Fatalf("find: %d", w.Code)
	}
	if err = f.db.FinishRun(ctx, run.RunID, core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	if w = post("grep", "stale", args); w.Code != 403 {
		t.Fatalf("stale lookup: %d", w.Code)
	}
}

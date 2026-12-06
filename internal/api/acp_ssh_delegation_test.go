//go:build linux || darwin

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

func TestSSHACPDelegatedRunKeepsFileWriteApproval(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	emp, err := f.db.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil {
		t.Fatalf("load researcher: %v", err)
	}
	emp.ProviderID, emp.ModelID, emp.ToolCapabilities = core.ACPProviderID, "fixture-model", []string{"files"}
	child := &core.Task{ID: "task-ssh-acp-child", ParentID: "task-ssh-coordinator", ProjectID: f.project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect}
	const runID = "run-ssh-acp-child"
	var approvals atomic.Int32
	var broker *permissions.Broker
	broker = permissions.New(2*time.Second, func(r permissions.Request) {
		if r.Status != "pending" {
			return
		}
		expected := remoteResource(f.project.Workspace.CanonicalRoot, "input.txt")
		if r.Capability != "file_write" || r.RunID != runID || r.TaskID != child.ID || r.ProjectID != child.ProjectID || r.EmployeeID != emp.ID || r.Resource != expected {
			t.Errorf("unexpected approval: %+v", r)
			return
		}
		if err := broker.Resolve(r.ID, approvals.Add(1) == 2); err != nil {
			t.Error(err)
		}
	})
	srv := NewServer(f.db, nil, nil, f.remoteRoot)
	srv.ConfigureServices(Services{DataDir: t.TempDir(), Remote: f.svc, Permissions: broker})
	setup, err := srv.PrepareRemoteRun(ctx, child, f.project, emp, runID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Cleanup()
	if setup.ACPCoordinatorSocket != "" || setup.Env != nil {
		t.Fatal("SSH child inherited coordinator or Pi credentials")
	}
	if _, err := setup.ClientFactory(piruntime.Config{ACPCoordinatorSocket: "/not-the-run/socket"}); err == nil {
		t.Fatal("accepted a foreign coordinator socket")
	}
	stop := errors.New("capture ACP transport config without spawning agy")
	var socket string
	client, err := setup.ClientFactory(piruntime.Config{ProviderID: emp.ProviderID, ModelID: emp.ModelID, Env: map[string]string{"BOTSTEAM_RUN_TOKEN": "must-not-leak"}, TransportFactory: func(_ context.Context, cfg piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
		socket = cfg.ACPRemoteSocket
		if cfg.ACPCoordinatorSocket != "" {
			t.Error("SSH child received coordinator tools")
		}
		if len(cfg.Env) != 0 {
			t.Error("local Pi credentials reached ACP")
		}
		return nil, stop
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Start(ctx); !errors.Is(err, stop) || socket == "" {
		t.Fatalf("ACP binding not delivered: %v", err)
	}
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	type result struct {
		Tools   []struct{ Name string }
		IsError bool
		Content []struct{ Text string }
	}
	id := 0
	call := func(method string, params any) result {
		t.Helper()
		id++
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result result
			Error  json.RawMessage
		}
		if err := dec.Decode(&response); err != nil || len(response.Error) != 0 {
			t.Fatalf("MCP %s: %v %s", method, err, response.Error)
		}
		return response.Result
	}
	readArgs := map[string]any{"name": "ssh_read", "arguments": map[string]any{"path": "input.txt"}}
	if !call("tools/call", readArgs).IsError {
		t.Fatal("tool executed before its Run was ready")
	}
	setup.RemoteReady()
	var names []string
	for _, tool := range call("tools/list", nil).Tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, ",") != "ssh_list,ssh_read,ssh_grep,ssh_find,ssh_write,ssh_edit" {
		t.Fatalf("unexpected file-only ACP loadout: %v", names)
	}
	read := call("tools/call", readArgs)
	var snapshot struct{ Content, Version string }
	if read.IsError || len(read.Content) != 1 || json.Unmarshal([]byte(read.Content[0].Text), &snapshot) != nil || snapshot.Version == "" || !strings.Contains(snapshot.Content, "remote-original") {
		t.Fatalf("expected versioned SSH read: %+v", read)
	}
	edit := map[string]any{"name": "ssh_edit", "arguments": map[string]any{"path": "input.txt", "content": "delegated-write\n", "expected_version": snapshot.Version}}
	if got := call("tools/call", edit); !got.IsError || approvals.Load() != 1 {
		t.Fatalf("denied edit unexpectedly succeeded: %+v, approvals=%d", got, approvals.Load())
	}
	path := filepath.Join(f.remoteRoot, "input.txt")
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != snapshot.Content {
		t.Fatalf("denied edit changed remote file: %q, %v", bytes, err)
	}
	if got := call("tools/call", edit); got.IsError || approvals.Load() != 2 {
		t.Fatalf("approved edit failed: %+v, approvals=%d", got, approvals.Load())
	}
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != "delegated-write\n" {
		t.Fatalf("approved edit did not reach remote file: %q, %v", bytes, err)
	}
	// The same SSH publication path keeps the turn-diff receipt for ACP; the
	// denied attempt published nothing and so left no receipt.
	patches, _, err := srv.readTurnPatches([]any{patchKey(child.ProjectID, child.ID, "input.txt")})
	if err != nil || len(patches) != 1 || patches[0].Tool != "edit" || patches[0].EmployeeID != emp.ID || len(patches[0].Lines) != 2 ||
		patches[0].Lines[0] != (patchLine{"-", 1, "remote-original\n"}) || patches[0].Lines[1] != (patchLine{"+", 1, "delegated-write\n"}) {
		t.Fatalf("ACP SSH edit receipt: %+v %v", patches, err)
	}
	_ = conn.Close()
	if _, err := setup.CleanupProof(ctx); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("unix", socket, time.Second); err == nil {
		conn.Close()
		t.Fatal("delegated ACP Run MCP socket survived cleanup")
	}
}

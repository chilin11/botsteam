//go:build darwin

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

const (
	acpParallelVersion = "1.5.27"
	acpParallelModel   = "fixture-model"
	acpParallelPrompt  = "ACP parallel fixture: "
	acpParallelFile    = "input.txt"
)

// The Engine, ACP manager/bridge, stdio MCP relay, and Run-bound SSH tools are
// real. The loopback fixture dispatches the SSH helper in-process, and a fake
// agy speaks ACP without signing in or interpreting agy's native tool policy.
func TestACPParallelSSHRunIsolation(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(t.Context()), 30*time.Second)
	defer cancel()
	data := t.TempDir()
	manager := newACPParallelFixtureManager(t, data)

	emp, err := f.db.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil {
		t.Fatalf("load fixture Bot: %v", err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Disabled = core.ACPProviderID, acpParallelModel, "off", false
	emp.ToolCapabilities = []string{"files"}
	if err := f.db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}

	rootB, localRoot := filepath.Join(f.dir, "remote-project-b"), t.TempDir()
	if err := os.Mkdir(rootB, 0700); err != nil {
		t.Fatal(err)
	}
	for root, marker := range map[string]string{f.remoteRoot: "remote-a", rootB: "remote-b", localRoot: "local"} {
		if err := os.WriteFile(filepath.Join(root, acpParallelFile), []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Both SSH workspaces share an authority, but even the same relative path
	// must refer to different files. All three tasks use the same ACP manager.
	ref, err := f.svc.Manager.Resolve(ctx, f.id, rootB)
	if err != nil {
		t.Fatal(err)
	}
	workspaceB := *f.project.Workspace
	workspaceB.CanonicalRoot, workspaceB.RootIdentity = ref.CanonicalRoot, ref.RootIdentity
	projectB := *f.project
	projectB.ID, projectB.Workspace = "proj_acp_parallel_b", &workspaceB
	projectLocal := *f.project
	projectLocal.ID, projectLocal.RootPath, projectLocal.Workspace = "proj_acp_parallel_local", localRoot, nil
	for _, p := range []*core.Project{&projectB, &projectLocal} {
		if err := f.db.UpsertProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	broker := permissions.New(time.Minute, nil)
	var srv *Server
	eng := engine.NewEngine(f.db, engine.Options{
		MaxConcurrentRuns: 3, SessionDir: filepath.Join(data, "sessions"),
		RemoteWorkspace: f.svc.Workspace, SSHMCPAvailable: manager.SSHMCPAvailable, ACPTransport: manager.Factory,
		PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
			if p.Workspace.IsRemote() {
				return srv.PrepareRemoteRun(ctx, task, p, emp, runID, "")
			}
			return srv.PrepareACPCoordinator(ctx, task, p, emp, runID)
		},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := eng.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	srv = NewServer(f.db, eng, nil, localRoot)
	srv.ConfigureServices(Services{DataDir: data, Remote: f.svc, Permissions: broker, Antigravity: manager})

	submit := func(p *core.Project, marker string) *core.Task {
		t.Helper()
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{
			ProjectID: p.ID, AssignedEmployeeID: emp.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: acpParallelPrompt + marker,
		})
		if err != nil {
			t.Fatalf("submit %s: %v", marker, err)
		}
		return task
	}
	load := func(task *core.Task) *core.Task {
		t.Helper()
		row, err := f.db.GetTask(ctx, task.ID)
		if err != nil || row == nil {
			t.Fatalf("load %s: %v", task.Title, err)
		}
		return row
	}
	wait := func(what string, ready func() bool, active ...*core.Task) {
		t.Helper()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for ctx.Err() == nil {
			if ready() {
				return
			}
			for _, task := range active {
				if row := load(task); store.Terminal(row.Status) {
					t.Fatalf("%s while waiting for %s: %s: %s", task.Title, what, row.Status, row.ResultSummary)
				}
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
		t.Fatalf("waiting for %s: %v", what, ctx.Err())
	}
	approvals := func() map[string]permissions.Request {
		t.Helper()
		byTask := map[string]permissions.Request{}
		for _, r := range broker.List("") {
			if _, dup := byTask[r.TaskID]; dup {
				t.Fatalf("unexpected duplicate approval: %+v", r)
			}
			byTask[r.TaskID] = r
		}
		return byTask
	}
	remoteRuns := func() map[string]store.RemoteExecution {
		t.Helper()
		rows, err := f.db.ListRemoteExecutions(ctx, f.project.Workspace.AuthorityID)
		if err != nil {
			t.Fatal(err)
		}
		byTask := map[string]store.RemoteExecution{}
		for _, row := range rows {
			if _, dup := byTask[row.TaskID]; dup {
				t.Fatalf("unexpected additional SSH Run: %+v", row)
			}
			byTask[row.TaskID] = row
		}
		return byTask
	}
	readSession := func(marker string) acpParallelSession {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(data, marker+".session"))
		var session acpParallelSession
		if err != nil || json.Unmarshal(raw, &session) != nil || session.ID == "" {
			t.Fatalf("%s ACP session: %s, %v", marker, raw, err)
		}
		return session
	}
	assertFile := func(root, want string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, acpParallelFile))
		if err != nil || string(raw) != want {
			t.Fatalf("%s/%s = %q, %v; want %q", root, acpParallelFile, raw, err, want)
		}
	}
	assertGone := func(path string) {
		t.Helper()
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be absent: %v", path, err)
		}
	}

	// Keep a native local prompt open; we are testing overlapping turns, not
	// simultaneous publication of the vendor's SSH-only policy files.
	local := submit(&projectLocal, "local")
	wait("local ACP prompt", func() bool {
		_, err := os.Stat(filepath.Join(data, "local.session"))
		return err == nil
	}, local)
	a, b := submit(f.project, "remote-a"), submit(&projectB, "remote-b")
	// Only a real read of each workspace's marker lets either agent reach its
	// edit. Holding both approvals forces overlap without timing assumptions.
	wait("two live SSH tool approvals", func() bool {
		got := approvals()
		return got[a.ID].Status == "pending" && got[b.ID].Status == "pending"
	}, a, b, local)
	requests, running := approvals(), remoteRuns()
	if len(requests) != 2 || len(running) != 2 || running[a.ID].RunID == running[b.ID].RunID || running[a.ID].Epoch == running[b.ID].Epoch {
		t.Fatalf("expected distinct live SSH Runs and approvals: executions=%+v, approvals=%+v", running, requests)
	}
	for task, workspace := range map[*core.Task]*core.WorkspaceRef{a: f.project.Workspace, b: &workspaceB} {
		r, x := requests[task.ID], running[task.ID]
		if x.State != "running" || x.RunID == "" || x.Epoch == "" || x.Workspace != *workspace || r.RunID != x.RunID || r.ProjectID != task.ProjectID ||
			r.EmployeeID != emp.ID || r.Capability != "file_write" || r.Resource != remoteResource(workspace.CanonicalRoot, acpParallelFile) {
			t.Fatalf("wrong SSH tool identity for %s: execution=%+v, approval=%+v", task.Title, x, r)
		}
	}
	localSession, aSession, bSession := readSession("local"), readSession("remote-a"), readSession("remote-b")
	if localSession.Socket != "" || aSession.Socket == "" || bSession.Socket == "" || aSession.Socket == bSession.Socket ||
		aSession.ID == bSession.ID || aSession.ID == localSession.ID || bSession.ID == localSession.ID {
		t.Fatalf("expected independent ACP sessions and SSH sockets: local=%+v, a=%+v, b=%+v", localSession, aSession, bSession)
	}
	if n, _, cleanup := eng.RuntimeActivity(); n != 3 || cleanup != 0 {
		t.Fatalf("expected three live runtimes, got %d (cleanup=%d)", n, cleanup)
	}

	if err := eng.CancelTask(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if row := load(a); row.Status != core.TaskCancelled {
		t.Fatalf("cancelled SSH task: %s: %s", row.Status, row.ResultSummary)
	}
	ack, err := os.ReadFile(filepath.Join(data, "remote-a.cancel"))
	if err != nil || string(ack) != aSession.ID {
		t.Fatalf("ACP cancellation reached the wrong session: %q, %v", ack, err)
	}
	assertGone(aSession.Socket)
	assertGone(filepath.Join(data, "remote-b.cancel"))
	assertGone(filepath.Join(data, "local.cancel"))
	if got := approvals(); got[a.ID].Status != "cancelled" || got[b.ID] != requests[b.ID] {
		t.Fatalf("stopping A must cancel only its approval: %+v", got)
	}
	if got := remoteRuns(); len(got) != 1 || got[b.ID].State != "running" || got[b.ID].RunID != running[b.ID].RunID || got[b.ID].Epoch != running[b.ID].Epoch {
		t.Fatalf("stopping A disturbed B's SSH fence: %+v", got)
	}
	assertFile(f.remoteRoot, "remote-a")
	assertFile(rootB, "remote-b")

	if err := broker.Resolve(requests[b.ID].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "local.release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for task, want := range map[*core.Task]string{b: "remote-b-edited", local: "local"} {
		wait(task.Title+" settlement", func() bool { return store.Terminal(load(task).Status) })
		if row := load(task); row.Status != core.TaskCompleted {
			t.Fatalf("%s: %s: %s", task.Title, row.Status, row.ResultSummary)
		}
		if reply, err := f.db.GetTaskFinalReply(ctx, task.ID); err != nil || reply == nil || reply.Text != want {
			t.Fatalf("%s: final reply = %+v, %v; want %q", task.Title, reply, err, want)
		}
	}
	assertFile(f.remoteRoot, "remote-a")
	assertFile(rootB, "remote-b-edited")
	assertFile(localRoot, "local")
	assertGone(bSession.Socket)
	if got := remoteRuns(); len(got) != 0 {
		t.Fatalf("SSH Runs did not settle cleanup: %+v", got)
	}
	release, err := manager.Acquire()
	if err != nil {
		t.Fatalf("ACP leases survived all three Runs: %v", err)
	}
	release()
}

func TestACPSSHBridgeRequiresAppendPrompt(t *testing.T) {
	data := t.TempDir()
	manager := newACPParallelFixtureManager(t, data)
	t.Setenv("ACP_PARALLEL_FIXTURE_NO_APPEND", "1")
	cwd := filepath.Join(data, "ssh-workspace")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := piruntime.Config{ProviderID: core.ACPProviderID, WorkDir: cwd, ACPRemoteSocket: filepath.Join(cwd, "unused.sock")}
	transport, err := manager.Factory(nil)(ctx, cfg, io.Discard)
	if err == nil {
		_ = transport.Stop(ctx)
		t.Fatal("started SSH ACP without systemPrompt.append")
	}
	if !strings.Contains(err.Error(), "SSH ACP requires systemPrompt.append support") {
		t.Fatalf("did not reject missing append capability before opening the SSH session: %v", err)
	}
}

func newACPParallelFixtureManager(t *testing.T, data string) *acp.Manager {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ACP_PARALLEL_FIXTURE_BIN", exe)
	t.Setenv("ACP_PARALLEL_FIXTURE_DIR", data)
	t.Setenv("HOME", data)
	t.Setenv("PATH", t.TempDir()) // no node/npm/browser installation or account tools
	bin := filepath.Join(data, "antigravity", "versions", acpParallelVersion, "agy")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	const script = "#!/bin/sh\nexec \"$ACP_PARALLEL_FIXTURE_BIN\" '-test.run=^TestACPParallelFixtureAgent$'\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(map[string]any{"version": acpParallelVersion, "path": "agy", "bytes": len(script)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "antigravity", "active.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	return acp.NewManager(data)
}

type acpParallelSession struct{ ID, Socket string }

type acpParallelMCP struct {
	Name, Command string
	Args          []string
}

// Invoked only by the fixture launcher. The prompt worker can block on a
// tool approval while the main loop still handles ACP cancel/close messages.
func TestACPParallelFixtureAgent(t *testing.T) {
	dir := os.Getenv("ACP_PARALLEL_FIXTURE_DIR")
	if dir == "" {
		t.Skip("ACP subprocess fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	var worker sync.WaitGroup
	defer func() { cancel(); worker.Wait() }()
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	write := func(v map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		v["jsonrpc"] = "2.0"
		_ = out.Encode(v)
	}
	reply := func(id json.RawMessage, result any) { write(map[string]any{"id": id, "result": result}) }
	sid, marker := core.NewID("fixture"), ""
	var servers []acpParallelMCP
	for {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				SessionID  string           `json:"sessionId"`
				ModelID    string           `json:"modelId"`
				MCPServers []acpParallelMCP `json:"mcpServers"`
				Prompt     []struct{ Text string }
			}
		}
		if err := in.Decode(&m); errors.Is(err, io.EOF) {
			return
		} else if err != nil {
			t.Fatal(err)
		}
		if m.Params.SessionID != "" && m.Params.SessionID != sid {
			t.Fatalf("%s sent to %q instead of %q", m.Method, m.Params.SessionID, sid)
		}
		switch m.Method {
		case "initialize":
			reply(m.ID, map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "fixture-agy", "version": acpParallelVersion}, "agentCapabilities": map[string]any{
				"sessionCapabilities": map[string]any{"close": map[string]any{}},
				"_meta":               map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]bool{"append": os.Getenv("ACP_PARALLEL_FIXTURE_NO_APPEND") != "1"}}},
			}})
		case "session/new":
			servers = servers[:0]
			for _, server := range m.Params.MCPServers {
				// Every ACP Run also carries BotsTeam's own member tools.
				if server.Name == "botsteam-tools" && len(server.Args) == 2 && server.Args[0] == "coordinator-mcp-stdio" && filepath.IsAbs(server.Args[1]) {
					continue
				}
				servers = append(servers, server)
			}
			reply(m.ID, map[string]any{"sessionId": sid, "models": map[string]any{"currentModelId": acpParallelModel, "availableModels": []map[string]string{{"modelId": acpParallelModel, "name": "Fixture"}}}})
		case "session/set_model":
			if m.Params.SessionID != sid || m.Params.ModelID != acpParallelModel {
				t.Fatalf("unexpected set_model %q for %q", m.Params.ModelID, m.Params.SessionID)
			}
			reply(m.ID, map[string]any{})
		case "session/prompt":
			if marker != "" || m.Params.SessionID != sid || len(m.Params.Prompt) != 1 {
				t.Fatal("expected a single fixture prompt for this session")
			}
			_, marker, _ = strings.Cut(m.Params.Prompt[0].Text, acpParallelPrompt)
			marker = strings.TrimSpace(marker)
			if marker != "local" && marker != "remote-a" && marker != "remote-b" {
				t.Fatalf("unknown fixture prompt: %q", marker)
			}
			session := acpParallelSession{ID: sid}
			var server acpParallelMCP
			if marker == "local" {
				if len(servers) != 0 {
					t.Fatalf("local session received unexpected MCP servers: %+v", servers)
				}
			} else {
				if len(servers) != 1 || servers[0].Name != "botsteam-ssh" || servers[0].Command != os.Getenv("ACP_PARALLEL_FIXTURE_BIN") ||
					len(servers[0].Args) != 2 || servers[0].Args[0] != "ssh-mcp-stdio" || !filepath.IsAbs(servers[0].Args[1]) {
					t.Fatalf("missing trusted Run MCP relay: %+v", servers)
				}
				server, session.Socket = servers[0], servers[0].Args[1]
			}
			path := filepath.Join(dir, marker+".session")
			raw, _ := json.Marshal(session)
			if err := os.WriteFile(path+".tmp", raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".tmp", path); err != nil {
				t.Fatal(err)
			}
			worker.Go(func() {
				text, err := acpParallelFixtureTurn(ctx, dir, marker, server)
				if ctx.Err() != nil {
					reply(m.ID, map[string]string{"stopReason": "cancelled"})
					return
				}
				if err != nil {
					write(map[string]any{"id": m.ID, "error": &acp.RPCError{Code: -32603, Message: err.Error()}})
					return
				}
				write(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{
					"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text},
				}}})
				reply(m.ID, map[string]string{"stopReason": "end_turn"})
			})
		case "session/cancel":
			if marker != "" && m.Params.SessionID == sid {
				if err := os.WriteFile(filepath.Join(dir, marker+".cancel"), []byte(sid), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cancel()
		case "session/close":
			reply(m.ID, map[string]any{})
		default:
			t.Fatalf("unexpected ACP fixture message %s", m.Method)
		}
	}
}

func acpParallelFixtureTurn(ctx context.Context, dir, marker string, server acpParallelMCP) (string, error) {
	if marker == "local" {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(filepath.Join(dir, "local.release")); err == nil {
				raw, err := os.ReadFile(acpParallelFile) // real local Run CWD, no SSH tools
				return string(raw), err
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-tick.C:
			}
		}
	}
	// The API test binary's ssh-mcp-stdio entry point runs the real Relay.
	cmd := exec.CommandContext(ctx, server.Command, server.Args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { stdin.Close(); _ = cmd.Wait() }()
	enc, dec := json.NewEncoder(stdin), json.NewDecoder(stdout)
	id := 0
	call := func(name string, args map[string]string, result any) error {
		id++
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}); err != nil {
			return err
		}
		var response struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := dec.Decode(&response); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if response.ID != id || response.Error != nil || response.Result.IsError || len(response.Result.Content) != 1 {
			return fmt.Errorf("%s: unexpected MCP response %+v", name, response)
		}
		return json.Unmarshal([]byte(response.Result.Content[0].Text), result)
	}
	path := map[string]string{"path": acpParallelFile}
	var before, after remotessh.FileSnapshot
	if err := call("ssh_read", path, &before); err != nil {
		return "", err
	}
	if before.Content != marker || before.Version == "" {
		return "", fmt.Errorf("%s read the wrong workspace: %+v", marker, before)
	}
	var edit struct{ OK bool }
	if err := call("ssh_edit", map[string]string{"path": acpParallelFile, "expected_version": before.Version, "content": before.Content + "-edited"}, &edit); err != nil {
		return "", err
	}
	if !edit.OK {
		return "", errors.New("SSH edit did not publish")
	}
	if err := call("ssh_read", path, &after); err != nil {
		return "", err
	}
	return after.Content, nil
}

//go:build linux || darwin

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// A RUNNING SSH Run whose connection drops (router reboot) must continue on a
// reconnected session using saved credentials, instead of failing every later
// tool call with "remote connection offline". The interrupted command is
// neither replayed nor left running, and the execution fence follows the new
// session so the engine can still settle the Run with a matching receipt.
func TestRunningRemoteRunRecoversToolsAfterConnectionLoss(t *testing.T) {
	dir := evalSymlinks(t, t.TempDir())
	os.Chmod(dir, 0700)
	home := filepath.Join(dir, "home")
	os.Mkdir(home, 0700)
	remoteRoot := filepath.Join(dir, "remote-project")
	os.Mkdir(remoteRoot, 0700)
	private := filepath.Join(dir, "remote-runtime")
	assets := filepath.Join(dir, "assets")
	os.Mkdir(assets, 0700)
	payload := []byte("fixture helper dispatches ServeHelper in process")
	os.WriteFile(filepath.Join(assets, "helper"), payload, 0600)
	sum := sha256.Sum256(payload)
	manifest, _ := json.Marshal(map[string]any{"protocol_major": remotessh.ProtocolMajor, "assets": []remotessh.HelperAsset{{OS: runtime.GOOS, Arch: runtime.GOARCH, File: "helper", Bytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}}})
	os.WriteFile(filepath.Join(assets, "manifest.json"), manifest, 0600)
	server := newKeySSH(t, home)

	credentials := credentialhost.New()
	startFakeVault(t, credentials)
	appData := filepath.Join(dir, "app")
	os.Mkdir(appData, 0700)
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(appData, "trust.json"), AssetsDir: assets, Credentials: credentials,
		SupportedTargets: map[string]bool{runtime.GOOS + "/" + runtime.GOARCH + ":posix": true},
		OnTrust:          func(context.Context, remotessh.TrustChallenge) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Manager.Close()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := NewServer(db, nil, nil, dir)
	srv.ConfigureServices(Services{Remote: svc, DataDir: appData, Permissions: permissions.New(time.Minute, nil)})
	ctx := context.Background()

	config, _ := json.Marshal(map[string]any{"label": "fixture", "hostname": server.host, "port": server.port, "user": "fixture-user", "auth_method": "password", "identity_file": "", "os": runtime.GOOS, "arch": runtime.GOARCH, "shell": "posix", "install_path": private, "sftp_path": private})
	record := &store.SSHProfileRecord{Config: config}
	if err = db.SaveSSHProfile(ctx, record); err != nil {
		t.Fatal(err)
	}
	profile := remotessh.Profile{ID: record.ID, Hostname: server.host, Port: server.port, User: "fixture-user", OS: runtime.GOOS, Arch: runtime.GOARCH, Shell: "posix", InstallPath: private, SFTPPath: private}
	id, err := svc.Manager.Connect(ctx, profile, remotessh.Credentials{Password: []byte("test-password")})
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.profiles[id] = profile
	svc.mu.Unlock()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		status, _ := svc.Manager.Status(id)
		if status.Stage == "awaiting_install" {
			svc.Manager.ApproveInstall(ctx, id, remotessh.InstallConsent{ManifestHash: status.Install.ManifestHash, Platform: status.Install.Platform})
		}
		if status.Stage == "ready" {
			break
		}
		if status.Stage == "error" || time.Now().After(deadline) {
			t.Fatalf("SSH setup: %+v", status)
		}
	}
	authority, status, _, err := svc.authorityOf(id)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.Manager.Resolve(ctx, id, remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	workspace := core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: authority, OS: runtime.GOOS, Arch: runtime.GOARCH, PathFlavor: "posix", CanonicalRoot: resolved.CanonicalRoot, RootIdentity: resolved.RootIdentity}
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.ID, project.RootPath, project.Workspace = "proj_ssh_rebind", "", &workspace
	if err = db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "rebind-task", ProjectID: project.ID, Title: "publish", Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader"}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	runID := "rebind-run"
	if err = db.CreateRun(ctx, &core.Run{ID: runID, TaskID: task.ID, EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}

	// The same binding PrepareRemoteRun creates for a Run.
	nonce, _ := newRunNonce()
	ref := remotessh.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: id, RemoteOS: workspace.OS, PathFlavor: workspace.PathFlavor, CanonicalRoot: workspace.CanonicalRoot, RootIdentity: workspace.RootIdentity}
	tools, err := svc.Manager.BindTools(id, remotessh.ToolRunRequest{RunHandle: runID, RunNonce: nonce, Workspace: ref})
	if err != nil {
		t.Fatal(err)
	}
	firstFence := fmt.Sprintf("%d:%s", status.Epoch, nonce)
	binding := &remoteToolBinding{runID: runID, authority: authority, ref: ref, tools: tools, fence: firstFence}
	svc.mu.Lock()
	svc.localTools[runID] = binding
	svc.mu.Unlock()
	if err = db.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: runID, TaskID: task.ID, ProjectID: project.ID, AuthorityID: authority, Epoch: firstFence, Workspace: workspace}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRemoteExecutionState(ctx, runID, firstFence, "running", nil); err != nil {
		t.Fatal(err)
	}

	shell := func(callID, command string) (remotessh.ShellResult, error) {
		t.Helper()
		io, err := srv.runTools(ctx, binding)
		if err != nil {
			return remotessh.ShellResult{}, err
		}
		io.Close()
		return binding.current().Shell(ctx, callID, command, 30)
	}
	logFile := filepath.Join(remoteRoot, "log")
	if out, err := shell("one", "printf one >> log"); err != nil || out.ExitCode != 0 {
		t.Fatalf("first command: %+v %v", out, err)
	}

	// A command is running when the network drops.
	interrupted := make(chan error, 1)
	go func() {
		_, err := shell("late", "sleep 3; printf late >> log")
		interrupted <- err
	}()
	time.Sleep(300 * time.Millisecond)
	server.drop()
	select {
	case err := <-interrupted:
		if err == nil {
			t.Fatal("a command interrupted by the connection loss reported success")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("interrupted command did not return")
	}
	if !tools.Offline() {
		t.Fatal("old session should be offline after the drop")
	}

	// The next tool call reconnects with the SAVED password and moves to a new
	// session once the helper's cleanup receipt is readable.
	deadline := time.Now().Add(20 * time.Second)
	for {
		io, err := srv.runTools(ctx, binding)
		if err == nil {
			io.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tools never recovered after reconnect: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	next := binding.current()
	if next == tools || next.Offline() {
		t.Fatal("Run still uses the lost session")
	}
	newFence := binding.Fence()
	if newFence == firstFence {
		t.Fatal("fence did not move to the new session")
	}
	rows, err := db.ListRemoteExecutions(ctx, authority)
	if err != nil || len(rows) != 1 || rows[0].Epoch != newFence || rows[0].State != "running" {
		t.Fatalf("durable fence after rebind: %+v %v", rows, err)
	}
	if out, err := shell("two", "printf two >> log"); err != nil || out.ExitCode != 0 {
		t.Fatalf("command after recovery: %+v %v", out, err)
	}
	time.Sleep(3500 * time.Millisecond) // the interrupted sleep would have finished by now
	if data, _ := os.ReadFile(logFile); string(data) != "onetwo" {
		t.Fatalf("interrupted command was replayed or kept running: %q", data)
	}
	// A recovered call ID is a new call; the old session's IDs are not reused.
	if _, err := next.Shell(ctx, "two", "printf replay >> log", 10); err == nil {
		t.Fatal("new session replayed a call ID")
	}

	// The engine settles the Run with the current session's receipt and fence.
	receipt, err := binding.close().Stop(ctx)
	if err != nil {
		t.Fatalf("cleanup proof: %v", err)
	}
	raw, _ := json.Marshal(receipt)
	if err = db.SetRemoteExecutionState(ctx, runID, binding.Fence(), "cleaned", raw); err != nil {
		t.Fatalf("settle with current fence: %v", err)
	}
	_, nonceNow, _ := splitRemoteEpoch(newFence)
	if receipt.RunNonce != nonceNow {
		t.Fatal("receipt does not belong to the current fence")
	}
	for _, group := range []string{"files", "shell"} {
		t.Run("ACP binding "+group, func(t *testing.T) { testACPRemoteBinding(t, srv, project, remoteRoot, group) })
	}
	// After cleanup started the binding is frozen: a later drop is not recovered.
	server.drop()
	for deadline := time.Now().Add(10 * time.Second); !next.Offline(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("second drop not observed")
		}
	}
	if err = srv.rebindRemoteTools(ctx, binding); err == nil || binding.current() != next || binding.Fence() != newFence {
		t.Fatalf("closed binding was rebound: %v", err)
	}
}

func testACPRemoteBinding(t *testing.T, srv *Server, project *core.Project, root, group string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	emp := &core.Employee{ID: "bot_frontend", ProviderID: core.ACPProviderID, ToolCapabilities: []string{group}}
	task := &core.Task{ID: "acp-ssh-task-" + group, ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Inspect"}
	run := "acp-ssh-run-" + group
	if err := srv.store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.CreateRun(ctx, &core.Run{ID: run, TaskID: task.ID, EmployeeID: emp.ID, Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	// No Pi extension or bridge URL. Only the Go broker is available.
	setup, err := srv.PrepareRemoteRun(ctx, task, project, emp, run, "")
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Cleanup()
	if len(setup.Env) != 0 || setup.ExtensionPath != "" {
		t.Fatal("general runtime granted", setup.Env)
	}
	if _, err = setup.ClientFactory(piruntime.Config{ProviderID: core.ACPProviderID}); err == nil {
		t.Fatal("missing transport accepted")
	}
	var socket string
	client, err := setup.ClientFactory(piruntime.Config{ProviderID: core.ACPProviderID, Env: map[string]string{"BOTSTEAM_RUN_TOKEN": "unexpected"}, TransportFactory: func(_ context.Context, c piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
		socket = c.ACPRemoteSocket
		if len(c.Env) != 0 {
			t.Fatal("ACP received Pi environment")
		}
		return nil, fmt.Errorf("fixture captures transport config only")
	}})
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Start(ctx)
	defer client.Close()
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	encode, decode := json.NewEncoder(conn), json.NewDecoder(conn)
	b := srv.services.Permissions
	seq := 0
	send := func(name string, args map[string]any) {
		t.Helper()
		seq++
		if err := encode.Encode(map[string]any{"jsonrpc": "2.0", "id": seq, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}); err != nil {
			t.Fatal(err)
		}
	}
	recv := func(name string, denied bool) string {
		t.Helper()
		var reply struct {
			Error  json.RawMessage
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := decode.Decode(&reply); err != nil || len(reply.Result.Content) != 1 || reply.Result.IsError != denied {
			t.Fatalf("%s: %+v, %v", name, reply, err)
		}
		return reply.Result.Content[0].Text
	}
	call := func(name, p string, denied bool) string {
		t.Helper()
		send(name, map[string]any{"path": p})
		return recv(name, denied)
	}
	waitPending := func(capability, resource string) permissions.Request {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, p := range b.List(project.ID) {
				if p.Status != "pending" {
					continue
				}
				if p.Capability != capability || p.Resource != resource || p.TaskID != task.ID || p.RunID != run || p.EmployeeID != emp.ID {
					t.Fatalf("wrong approval: %+v", p)
				}
				return p
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("missing %s approval for %s", capability, resource)
		return permissions.Request{}
	}
	decision := func(name string, args map[string]any, cap, resource string, allow, expectError bool) string {
		t.Helper()
		send(name, args)
		p := waitPending(cap, resource)
		if err := b.Resolve(p.ID, allow); err != nil {
			t.Fatal(err)
		}
		return recv(name, expectError)
	}
	call("ssh_read", "log", true) // preparing a socket never grants access before the durable running fence
	w := project.Workspace
	if err = srv.store.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: run, TaskID: task.ID, ProjectID: project.ID, AuthorityID: w.AuthorityID, Epoch: setup.RemoteEpoch, Workspace: *w}); err != nil {
		t.Fatal(err)
	}
	if err = srv.store.SetRemoteExecutionState(ctx, run, setup.RemoteEpoch, "running", nil); err != nil {
		t.Fatal(err)
	}
	setup.RemoteReady()
	// A local-only file in the private agent CWD is never visible via SSH.
	if err := os.WriteFile(filepath.Join(setup.WorkDir, "local-only"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if group == "shell" {
		call("ssh_read", "log", true)
		marker := "shell-marker"
		cmd := "printf success > " + marker + "; pwd"
		args := map[string]any{"command": cmd, "timeout": 5}
		decision("ssh_command", args, "shell", cmd, false, true)
		if _, err := os.Stat(filepath.Join(root, marker)); !os.IsNotExist(err) {
			t.Fatal("denied command executed", err)
		}
		result := decision("ssh_command", args, "shell", cmd, true, false)
		if !strings.Contains(result, root) {
			t.Fatal(result)
		}
		if got, err := os.ReadFile(filepath.Join(root, marker)); err != nil || string(got) != "success" {
			t.Fatal(string(got), err)
		}
		if _, err := os.Stat(filepath.Join(setup.WorkDir, marker)); !os.IsNotExist(err) {
			t.Fatal("local shell fallback", err)
		}
		decision("ssh_command", map[string]any{"command": "id", "sudo": true}, "sudo", "id", false, true)
	} else {
		send("ssh_command", map[string]any{"command": "pwd"})
		recv("disabled shell", true)
		call("ssh_read", "local-only", true)
		read := func(p string) remotessh.FileSnapshot {
			t.Helper()
			var f remotessh.FileSnapshot
			if err := json.Unmarshal([]byte(call("ssh_read", p, false)), &f); err != nil || f.Version == "" {
				t.Fatalf("read(%s): %+v %v", p, f, err)
			}
			return f
		}
		if read("log").Content != "onetwo" {
			t.Fatal("wrong remote root")
		}
		if err = os.WriteFile(filepath.Join(root, ".env"), []byte("hidden"), 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(root, ".netrc"), []byte("second SECRET"), 0600); err != nil {
			t.Fatal(err)
		}
		if list := call("ssh_list", ".", false); !strings.Contains(list, "log") || strings.Contains(list, ".env") || strings.Contains(list, ".netrc") {
			t.Fatal(list)
		}
		for _, tc := range [][2]string{{"ssh_read", "../outside"}, {"ssh_read", ".env"}, {"ssh_read", root + "/log"}, {"bash", "."}} {
			call(tc[0], tc[1], true)
		}
		if err = os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "alias")); err != nil {
			t.Fatal(err)
		}
		call("ssh_read", "alias", true)
		if err = os.WriteFile(filepath.Join(root, "long"), []byte(strings.Repeat("x", 64<<10)), 0600); err != nil {
			t.Fatal(err)
		}
		if f := read("long"); f.Content != strings.Repeat("x", 64<<10) {
			t.Fatal("incomplete content returned with full CAS version")
		}
		p := "acp-write.txt"
		resource := filepath.Join(root, p)
		args := map[string]any{"path": p, "content": "first"}
		for _, name := range []string{"ssh_write", "ssh_edit"} {
			send(name, args)
			recv(name, true)
		}
		args["expected_version"] = "missing"
		decision("ssh_write", args, "file_write", resource, false, true)
		if _, err := os.Stat(resource); !os.IsNotExist(err) {
			t.Fatal("denied write executed", err)
		}
		decision("ssh_write", args, "file_write", resource, true, false)
		f := read(p)
		if f.Content != "first" {
			t.Fatal(f)
		}
		args["content"] = "second"
		decision("ssh_write", args, "file_write", resource, true, true) // missing is create-only
		args["expected_version"] = f.Version
		decision("ssh_edit", args, "file_write", resource, true, false)
		args["content"] = "stale"
		decision("ssh_edit", args, "file_write", resource, true, true)
		if got := read(p); got.Content != "second" || got.Version == f.Version {
			t.Fatal(got)
		}
		for tool, pattern := range map[string]string{"ssh_grep": "second", "ssh_find": "*"} {
			send(tool, map[string]any{"pattern": pattern})
			if text := recv(tool, false); !strings.Contains(text, p) || strings.Contains(text, ".netrc") || strings.Contains(text, "SECRET") {
				t.Fatal(text)
			}
		}
		if _, err := os.Stat(filepath.Join(setup.WorkDir, p)); !os.IsNotExist(err) {
			t.Fatal("local write fallback", err)
		}
		// Cleanup must cancel (not approve) this in-flight file lease before joining the socket.
		args["expected_version"] = read(p).Version
		send("ssh_edit", args)
		waitPending("file_write", resource)
	}
	proof, err := setup.CleanupProof(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = srv.store.SetRemoteExecutionState(ctx, run, setup.RemoteFence(), "cleaned", proof); err != nil {
		t.Fatal(err)
	}
	if len(b.Claims(project.ID)) != 0 {
		t.Fatal("file lease survived cleanup")
	}
	for _, p := range b.List(project.ID) {
		if p.RunID == run && p.Status == "pending" {
			t.Fatal("approval survived cleanup")
		}
	}
	if group == "files" {
		if got, _ := os.ReadFile(filepath.Join(root, "acp-write.txt")); string(got) != "second" {
			t.Fatal("cleanup applied a pending edit")
		}
	}
	if c, err := net.DialTimeout("unix", socket, time.Second); err == nil {
		c.Close()
		t.Fatal("socket survives cleanup proof")
	}
	emp.ToolCapabilities = []string{}
	if _, err = srv.PrepareRemoteRun(ctx, task, project, emp, "denied", " "); err == nil {
		t.Fatal("disabled files group admitted")
	}
}

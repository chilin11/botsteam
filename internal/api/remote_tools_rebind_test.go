//go:build linux || darwin

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// A RUNNING SSH Run whose connection drops (router reboot) must continue on a
// reconnected session using saved credentials, instead of failing every later
// tool call with "remote connection offline". The interrupted command is
// neither replayed nor left running, and the execution fence follows the new
// session so the engine can still settle the Run with a matching receipt.
func TestRunningRemoteRunRecoversToolsAfterConnectionLoss(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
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
	srv.ConfigureServices(Services{Remote: svc, DataDir: appData})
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

//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func toolRunFixture(t *testing.T, afterBegin ...func()) (*ToolRun, *helperServer, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	private, _ := filepath.EvalSymlinks(t.TempDir())
	release := filepath.Join(private, "release-test")
	if err := os.Mkdir(release, 0700); err != nil {
		t.Fatal(err)
	}
	h := &helperServer{path: release, private: private, instance: "fixture", epoch: 1, ready: true, toolsOnly: true, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
	a, b := io.Pipe()
	c, d := io.Pipe()
	h.peer = newPeer(ctx, a, d, 1, func() { a.Close(); d.Close() }, func(ctx context.Context, f frame) (json.RawMessage, error) {
		out, err := h.handle(ctx, f)
		if f.Kind == "tools_begin" && err == nil && len(afterBegin) > 0 {
			afterBegin[0]()
		}
		return out, err
	}, nil)
	client := newPeer(ctx, c, b, 1, func() { c.Close(); b.Close() }, nil, nil)
	t.Cleanup(func() {
		client.fail(context.Canceled)
		h.peer.fail(context.Canceled)
		h.mu.Lock()
		runs := make([]*helperToolRun, 0, len(h.toolRuns))
		for _, r := range h.toolRuns {
			runs = append(runs, r)
		}
		h.mu.Unlock()
		for _, r := range runs {
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			r.stop(stop)
			done()
		}
		for _, w := range h.workspaces {
			w.Close()
		}
	})
	conn := &connection{peer: client, status: ConnectionStatus{ID: "test", Stage: "ready", Epoch: 1}, runs: map[string]*remoteTransport{}}
	m := &Manager{connections: map[string]*connection{"test": conn}}
	var ref WorkspaceRef
	if err := client.call(ctx, "", "resolve", struct{ Path string }{root}, &ref); err != nil {
		t.Fatal(err)
	}
	ref.AuthorityID = "test"
	r, err := m.BindTools("test", ToolRunRequest{RunHandle: "run-test", RunNonce: strings.Repeat("a", 48), Workspace: ref})
	if err != nil {
		t.Fatal(err)
	}
	return r, h, root
}
func TestToolSessionRunsRemoteShellWithoutAppSecretsAndNoReplay(t *testing.T) {
	t.Setenv("CPA_API_KEY", "must-stay-local")
	t.Setenv("BOTSTEAM_RUN_TOKEN", "must-stay-local")
	r, h, root := toolRunFixture(t)
	out, err := r.Shell(context.Background(), "build", "printf 'built' > artifact; printf '%s:%s' \"${CPA_API_KEY-unset}\" \"${BOTSTEAM_RUN_TOKEN-unset}\"; exit 7", 10)
	if err != nil || out.Output != "unset:unset" || out.ExitCode != 7 || out.Cleanup != "confirmed" {
		t.Fatalf("Shell=%+v %v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "artifact")); err != nil || string(data) != "built" {
		t.Fatalf("remote artifact: %q %v", data, err)
	}
	if _, err = r.Shell(context.Background(), "build", "printf replay >> artifact", 10); err == nil {
		t.Fatal("replayed Shell call")
	}
	proof, err := r.Stop(context.Background())
	if err != nil || proof.Cleanup != "confirmed" {
		t.Fatalf("stop=%+v %v", proof, err)
	}
	receipt, err := h.readReceipt("run-test", strings.Repeat("a", 48), 1)
	if err != nil || receipt.Cleanup != "confirmed" {
		t.Fatalf("durable receipt=%+v %v", receipt, err)
	}
	if _, err = r.Shell(context.Background(), "after", "true", 10); !errors.Is(err, ErrToolSessionClosed) || errors.Is(err, ErrOffline) {
		t.Fatalf("command after stop must report a closed tool session, not offline: %v", err)
	}
	r.Forget()
}
func TestToolSessionCancelJoinsProcessGroupAndConfirmsCleanup(t *testing.T) {
	r, _, root := toolRunFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		_, err := r.Shell(ctx, "long", "printf started > started; sleep 30; printf leaked > leaked", 60)
		finished <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Shell never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel=%v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("cancel did not join")
	}
	proof, err := r.Stop(context.Background())
	if err != nil || proof.Cleanup != "confirmed" {
		t.Fatalf("proof=%+v %v", proof, err)
	}
	if _, err := os.Stat(filepath.Join(root, "leaked")); !os.IsNotExist(err) {
		t.Fatal("cancelled command continued")
	}
}
func TestToolWireRejectsCredentialsAndLegacyPiLaunch(t *testing.T) {
	r, h, _ := toolRunFixture(t)
	raw, _ := json.Marshal(r.request)
	var request map[string]any
	json.Unmarshal(raw, &request)
	request["env"] = map[string]string{"API_KEY": "never-allowed"}
	raw, _ = json.Marshal(request)
	if _, err := h.handle(context.Background(), frame{Kind: "tools_begin", Run: r.request.RunHandle, Body: raw}); err == nil {
		t.Fatal("Provider environment accepted")
	}
	if _, err := h.handle(context.Background(), frame{Kind: "start", Run: "old", Body: json.RawMessage(`{}`)}); err == nil || !strings.Contains(err.Error(), "must stay local") {
		t.Fatalf("legacy launch: %v", err)
	}
}
func TestRuntimeHomeConflictDoesNotWeakenDirectoryProtection(t *testing.T) {
	r, _, home := toolRunFixture(t)
	_ = r
	if err := validateRuntimeHome(home, home); err == nil || !strings.Contains(err.Error(), "private_install_base_is_account_home") {
		t.Fatalf("missing actionable diagnosis: %v", err)
	}
	if _, err := makeDirectory(home, "blocked", home); !errors.Is(err, ErrEscape) {
		t.Fatalf("home protection removed: %v", err)
	}
	private := filepath.Join(home, ".botsteam-remote")
	os.Mkdir(private, 0700)
	if err := validateRuntimeHome(private, home); err != nil {
		t.Fatal(err)
	}
	if _, err := makeDirectory(home, "project", private); err != nil {
		t.Fatal(err)
	}
	if _, err := makeDirectory(private, "blocked", private); !errors.Is(err, ErrEscape) {
		t.Fatal("private subtree writable")
	}
	if _, err := OpenFileWorkspace(home, private); err == nil {
		t.Fatal("private ancestor accepted as workspace")
	}
	for _, p := range []Profile{{Hostname: "host", User: "dev", Port: 22, OS: "linux", Arch: "amd64", Shell: "posix", InstallPath: "/home/dev", SFTPPath: "/home/dev"}, {Hostname: "host", User: "root", Port: 22, OS: "linux", Arch: "amd64", Shell: "posix", InstallPath: "/root", SFTPPath: "/root"}} {
		if err := validateProfile(p); err == nil {
			t.Fatal("whole-home profile accepted")
		}
	}
}
func TestConcurrentToolSessionStopReturnsOneDurableProof(t *testing.T) {
	r, _, _ := toolRunFixture(t)
	if err := r.Begin(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p, e := r.Stop(context.Background()); e != nil || p.Cleanup != "confirmed" {
				t.Errorf("stop=%+v %v", p, e)
			}
		}()
	}
	wg.Wait()
}

func TestToolSessionLostBeginAckCanProveCleanupWithoutLeakingBinding(t *testing.T) {
	created, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r, _, _ := toolRunFixture(t, func() { once.Do(func() { close(created) }); <-release })
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- r.Begin(ctx) }()
	select {
	case <-created:
	case <-time.After(3 * time.Second):
		t.Fatal("begin did not reach helper")
	}
	if err := <-result; !errors.Is(err, ErrCleanupUnknown) {
		t.Fatalf("lost ACK=%v", err)
	}
	proof, err := r.Stop(context.Background())
	if err != nil || proof.Cleanup != "confirmed" {
		t.Fatalf("lost ACK cleanup=%+v %v", proof, err)
	}
	r.Forget()
	r.conn.mu.Lock()
	remaining := len(r.conn.toolRuns)
	r.conn.mu.Unlock()
	if remaining != 0 {
		t.Fatal("lost ACK leaked connection binding")
	}
}

func TestToolSessionFileWorkspaceCannotFollowAReplacementConnection(t *testing.T) {
	old, _, _ := toolRunFixture(t)
	io, err := old.Workspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	io.Close()
	replacement, _, _ := toolRunFixture(t)
	manager := &Manager{connections: map[string]*connection{"test": replacement.conn}}
	_ = manager // even replacing the ID registry cannot change the frozen binding
	old.conn.mu.Lock()
	old.conn.status.Stage = "lost"
	old.conn.mu.Unlock()
	if _, err = old.Workspace(context.Background()); !errors.Is(err, ErrOffline) {
		t.Fatalf("old file tool followed reconnect: %v", err)
	}
	if _, err = replacement.Workspace(context.Background()); err != nil {
		t.Fatalf("new connection unavailable: %v", err)
	}
}

func TestStoppedToolSessionRejectsPreviouslyOpenedFileHandle(t *testing.T) {
	r, _, root := toolRunFixture(t)
	w, err := r.Workspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err = w.Apply(context.Background(), "before", "missing", "allowed"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Apply(context.Background(), "after", "missing", "forbidden"); err == nil {
		t.Fatal("stopped Run retained a mutable file handle")
	}
	if _, err = os.Stat(filepath.Join(root, "after")); !os.IsNotExist(err) {
		t.Fatal("write occurred after cleanup proof")
	}
}

// A lost session is replaced only after ITS OWN durable receipt is adopted;
// a receipt for another nonce/epoch never confirms cleanup.
func TestLostToolSessionAdoptsOnlyItsOwnReceipt(t *testing.T) {
	r, h, _ := toolRunFixture(t)
	if r.Offline() {
		t.Fatal("ready session reported offline")
	}
	if _, _, _, needed := r.CleanupFence(); needed {
		t.Fatal("a session never begun needs no receipt")
	}
	if err := r.Begin(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Helper-side cleanup on heartbeat loss persists the receipt.
	h.mu.Lock()
	live := h.toolRuns["run-test"]
	h.mu.Unlock()
	if _, err := live.stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.conn.mu.Lock()
	r.conn.status.Stage = "lost"
	r.conn.mu.Unlock()
	if !r.Offline() {
		t.Fatal("lost session reported online")
	}
	handle, nonce, epoch, needed := r.CleanupFence()
	if !needed || handle != "run-test" || nonce != strings.Repeat("a", 48) || epoch != 1 {
		t.Fatalf("fence=%s %s %d %v", handle, nonce, epoch, needed)
	}
	receipt, err := h.readReceipt(handle, nonce, epoch)
	if err != nil {
		t.Fatal(err)
	}
	forged := receipt
	forged.RunNonce = strings.Repeat("b", 48)
	if r.AdoptReceipt(forged) == nil {
		t.Fatal("adopted a receipt for another session")
	}
	stale := receipt
	stale.Epoch = 2
	if r.AdoptReceipt(stale) == nil {
		t.Fatal("adopted a receipt from another epoch")
	}
	if err = r.AdoptReceipt(receipt); err != nil {
		t.Fatal(err)
	}
	if _, _, _, needed = r.CleanupFence(); needed {
		t.Fatal("adopted receipt still pending")
	}
	if proof, err := r.Stop(context.Background()); err != nil || proof.RunNonce != nonce || proof.Cleanup != "confirmed" {
		t.Fatalf("stop after adopt=%+v %v", proof, err)
	}
	r.Forget()
	m := &Manager{connections: map[string]*connection{"test": r.conn}}
	m.mu.Lock()
	m.pruneLocked()
	remaining := len(m.connections)
	m.mu.Unlock()
	if remaining != 0 {
		t.Fatal("idle lost connection was kept; repeated drops would exhaust the limit")
	}
}

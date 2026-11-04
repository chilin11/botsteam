//go:build linux || darwin

package api

import (
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSSHPasswordsSavedAfterAuthenticationAndReusedAfterVerifiedHost(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.Chmod(dir, 0700)
	assets := filepath.Join(dir, "assets")
	os.Mkdir(assets, 0700)
	payload := []byte("fixture helper dispatched in process")
	os.WriteFile(filepath.Join(assets, "helper"), payload, 0600)
	sum := sha256.Sum256(payload)
	manifest, _ := json.Marshal(map[string]any{"protocol_major": remotessh.ProtocolMajor, "assets": []remotessh.HelperAsset{{OS: runtime.GOOS, Arch: runtime.GOARCH, File: "helper", Bytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}}})
	os.WriteFile(filepath.Join(assets, "manifest.json"), manifest, 0600)
	vault := credentialhost.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	online, stop := context.WithCancel(ctx)
	stop()
	vault.Poll(online)
	var mu sync.Mutex
	stored := map[credentialhost.Scope]string{}
	gets, sets := 0, 0
	serveVault := func(h *credentialhost.Host) {
		online, stop := context.WithCancel(ctx)
		stop()
		h.Poll(online)
		go func() {
			for ctx.Err() == nil {
				cmd := h.Poll(ctx)
				if cmd == nil {
					continue
				}
				out := credentialhost.Result{ID: cmd.ID, OK: true}
				mu.Lock()
				switch cmd.Action {
				case "get":
					gets++
					out.Secret = stored[cmd.Scope]
				case "set":
					sets++
					stored[cmd.Scope] = cmd.Secret
				}
				mu.Unlock()
				h.Complete(out)
			}
		}()
	}
	serveVault(vault)
	host, port := localToolSSH(t)
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts"), AssetsDir: assets, Credentials: vault, SupportedTargets: map[string]bool{runtime.GOOS + "/" + runtime.GOARCH + ":posix": true}, OnTrust: func(context.Context, remotessh.TrustChallenge) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Manager.Close()
	profile := remotessh.Profile{ID: "saved", Hostname: host, Port: port, User: "fixture-user", OS: runtime.GOOS, Arch: runtime.GOARCH, Shell: "posix", InstallPath: filepath.Join(dir, "runtime"), SFTPPath: filepath.Join(dir, "runtime")}
	connect := func(password string, wantReady bool) remotessh.ConnectionStatus {
		t.Helper()
		id, err := svc.Manager.Connect(ctx, profile, remotessh.Credentials{Password: []byte(password)})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			status, _ := svc.Manager.Status(id)
			if status.Stage == "awaiting_install" {
				if err := svc.Manager.ApproveInstall(ctx, id, remotessh.InstallConsent{ManifestHash: status.Install.ManifestHash, Platform: status.Install.Platform}); err != nil {
					t.Fatal(err)
				}
			}
			if status.Stage == "ready" {
				if !wantReady {
					t.Fatal("unexpected authentication success")
				}
				return status
			}
			if status.Stage == "error" || status.Stage == "blocked" {
				if wantReady {
					t.Fatalf("connection failed: %+v", status)
				}
				return status
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("connect timed out")
		return remotessh.ConnectionStatus{}
	}
	first := connect("test-password", true)
	if first.CredentialState != "saved" || first.HostKey == "" {
		t.Fatalf("%+v", first)
	}
	// A fresh Go vault simulates an App restart: only the fake desktop's encrypted
	// store surrogate survives; no SSH password is supplied on this connect.
	if err := svc.Manager.Disconnect(ctx, first.ID, first.Epoch, false); err != nil {
		t.Fatal(err)
	}
	restoredOpts := svc.opts
	restoredOpts.Credentials = credentialhost.New()
	serveVault(restoredOpts.Credentials)
	restored, err := NewRemoteService(restoredOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Manager.Close()
	svc = restored
	second := connect("", true)
	if second.CredentialState != "saved" {
		t.Fatal(second)
	}
	mu.Lock()
	initialSets := sets
	mu.Unlock()
	bad := connect("wrong-password", false)
	if strings.Contains(bad.Reason, "wrong-password") {
		t.Fatal("secret in status")
	}
	mu.Lock()
	defer mu.Unlock()
	if sets != initialSets {
		t.Fatal("failed authentication overwrote saved password")
	}
	if len(stored) != 1 {
		t.Fatal("credential scope mismatch")
	}
	if gets < 1 {
		t.Fatal("restarted manager did not fetch saved password")
	}
}

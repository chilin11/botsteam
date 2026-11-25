//go:build linux || darwin

package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// keySSH is a loopback SSH/SFTP server accepting the fixture password or any
// key listed in home/.ssh/authorized_keys. `sh -c` commands really run with
// HOME=home, so the authorized_keys script is exercised end to end.
type keySSH struct {
	host                    string
	port                    int
	passwordOK, publicKeyOK atomic.Int32
	mu                      sync.Mutex
	clients                 []*ssh.ServerConn
}

// drop closes every live server connection, like a router reboot: the client
// sees its transport die and the helper loses its peer.
func (k *keySSH) drop() {
	k.mu.Lock()
	clients := k.clients
	k.clients = nil
	k.mu.Unlock()
	for _, c := range clients {
		c.Close()
	}
}

func newKeySSH(t *testing.T, home string) *keySSH {
	t.Helper()
	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hostKey)
	fixture := &keySSH{}
	config := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if string(p) != "test-password" {
				return nil, fmt.Errorf("denied")
			}
			fixture.passwordOK.Add(1)
			return nil, nil
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			data, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
			for len(data) > 0 {
				allowed, _, _, rest, err := ssh.ParseAuthorizedKey(data)
				if err != nil {
					break
				}
				if bytes.Equal(allowed.Marshal(), key.Marshal()) {
					fixture.publicKeyOK.Add(1)
					return nil, nil
				}
				data = rest
			}
			return nil, fmt.Errorf("unknown key")
		},
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		listener.Close()
		fixture.drop()
	})
	helperExec := regexp.MustCompile(`^exec '([^']+)/botsteam-remote' serve --install '([^']+)' --nonce ([a-f0-9]{48})$`)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				server, chans, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					conn.Close()
					return
				}
				fixture.mu.Lock()
				fixture.clients = append(fixture.clients, server)
				fixture.mu.Unlock()
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range chans {
					if incoming.ChannelType() != "session" {
						incoming.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					ch, reqs, err := incoming.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for request := range reqs {
							var p struct{ Value string }
							ssh.Unmarshal(request.Payload, &p)
							switch {
							case request.Type == "subsystem" && p.Value == "sftp":
								request.Reply(true, nil)
								if server, err := sftp.NewServer(ch); err == nil {
									server.Serve()
									server.Close()
								}
								return
							case request.Type == "exec" && helperExec.MatchString(p.Value):
								match := helperExec.FindStringSubmatch(p.Value)
								request.Reply(true, nil)
								err := remotessh.ServeHelper(ctx, remotessh.HelperOptions{NativePath: match[2], Nonce: match[3], Stdin: ch, Stdout: ch})
								code := uint32(0)
								if err != nil {
									code = 1
								}
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
								return
							case request.Type == "exec" && strings.HasPrefix(p.Value, "sh -c '"):
								request.Reply(true, nil)
								cmd := exec.Command("/bin/sh", "-c", p.Value)
								cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
								cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
								code := uint32(0)
								if err := cmd.Run(); err != nil {
									code = 1
								}
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
								return
							default:
								request.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	fixture.host = host
	fixture.port, _ = strconv.Atoi(port)
	return fixture
}

// fakeVault answers the desktop credential bridge like Electron safeStorage.
type fakeVault struct {
	mu    sync.Mutex
	saved map[credentialhost.Scope]string
}

func startFakeVault(t *testing.T, h *credentialhost.Host) *fakeVault {
	v := &fakeVault{saved: map[credentialhost.Scope]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	polling := make(chan struct{})
	go func() {
		once := sync.Once{}
		for ctx.Err() == nil {
			go once.Do(func() { time.Sleep(20 * time.Millisecond); close(polling) })
			c := h.Poll(ctx)
			if c == nil {
				continue
			}
			v.mu.Lock()
			out := credentialhost.Result{ID: c.ID, OK: true}
			switch c.Action {
			case "set":
				v.saved[c.Scope] = c.Secret
			case "get":
				out.Secret = v.saved[c.Scope]
			case "delete":
				delete(v.saved, c.Scope)
			case "forget":
				for key := range v.saved {
					if key.Host == c.Scope.Host && key.Port == c.Scope.Port && key.User == c.Scope.User {
						delete(v.saved, key)
					}
				}
			}
			v.mu.Unlock()
			h.Complete(out)
		}
	}()
	<-polling
	return v
}

func (v *fakeVault) kinds() map[string]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := map[string]string{}
	for scope, secret := range v.saved {
		out[scope.Kind] = secret
	}
	return out
}

func TestSSHPasswordlessSetupAndReconnect(t *testing.T) {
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
	vault := startFakeVault(t, credentials)
	// Trust is answered once for the first login; every later connection must
	// match the pinned key without asking again.
	var trustPrompts atomic.Int32
	appData := filepath.Join(dir, "app")
	os.Mkdir(appData, 0700)
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(appData, "trust.json"), AssetsDir: assets, Credentials: credentials,
		SupportedTargets: map[string]bool{runtime.GOOS + "/" + runtime.GOARCH + ":posix": true},
		OnTrust:          func(context.Context, remotessh.TrustChallenge) (bool, error) { trustPrompts.Add(1); return true, nil }})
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

	connect := func(password string) string {
		t.Helper()
		id, err := svc.Manager.Connect(ctx, profile, remotessh.Credentials{Password: []byte(password)})
		if err != nil {
			t.Fatal(err)
		}
		svc.mu.Lock()
		svc.profiles[id] = profile
		svc.mu.Unlock()
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, _ := svc.Manager.Status(id)
			if status.Stage == "awaiting_install" {
				svc.Manager.ApproveInstall(ctx, id, remotessh.InstallConsent{ManifestHash: status.Install.ManifestHash, Platform: status.Install.Platform})
			}
			if status.Stage == "ready" {
				return id
			}
			if status.Stage == "error" || time.Now().After(deadline) {
				t.Fatalf("SSH setup: %+v", status)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	var authority string
	readyID := func() (string, uint64) {
		t.Helper()
		id, status, err := svc.Connection(authority)
		if err != nil {
			t.Fatalf("no ready connection: %v", err)
		}
		return id, status.Epoch
	}
	disconnect := func() {
		t.Helper()
		id, epoch := readyID()
		if err := svc.Manager.Disconnect(ctx, id, epoch, false); err != nil {
			t.Fatal(err)
		}
	}
	reconnect := func(projectID string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.handleSSHReconnect(w, httptest.NewRequest("POST", "/api/ssh/reconnect", strings.NewReader(`{"project_id":"`+projectID+`"}`)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	id := connect("test-password")
	authority, _, _, err = svc.authorityOf(id)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := svc.Manager.Resolve(ctx, id, remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.ID, project.RootPath = "proj_ssh_reconnect", ""
	project.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: authority, OS: runtime.GOOS, Arch: runtime.GOARCH, PathFlavor: "posix", CanonicalRoot: ref.CanonicalRoot, RootIdentity: ref.RootIdentity}
	if err = db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if vault.kinds()["ssh-password"] != "test-password" {
		t.Fatalf("password was not saved to the vault: %v", vault.kinds())
	}

	// 1. A password profile reconnects with its saved password, no prompt.
	disconnect()
	if code, out := reconnect(project.ID); code != 200 || out["status"] != "ready" {
		t.Fatalf("password reconnect: %d %v", code, out)
	}

	// 2. Without a saved password the user is sent to the password dialog.
	_, live, _ := svc.Connection(authority)
	passwordScope := remotessh.CredentialScope(profile, live.HostKey, "ssh-password", "")
	if err = credentials.Delete(ctx, passwordScope); err != nil {
		t.Fatal(err)
	}
	disconnect()
	code, out := reconnect(project.ID)
	if code != 409 || out["status"] != "needs_credential" || out["profile_id"] != record.ID {
		t.Fatalf("missing password must ask for it: %d %v", code, out)
	}

	// 3. Passwordless setup over a password session.
	id = connect("test-password")
	w := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"profile_id":%q,"profile_revision":%d}`, record.ID, record.Revision)))
	request.SetPathValue("id", id)
	srv.handleSSHSetupKey(w, request)
	if w.Code != 200 {
		t.Fatalf("setup-key: %d %s", w.Code, w.Body)
	}
	var setup struct {
		Profile        store.SSHProfileRecord `json:"profile"`
		KeyFingerprint string                 `json:"key_fingerprint"`
		KeyEncrypted   bool                   `json:"key_encrypted"`
		AuthorizedKeys string                 `json:"authorized_keys"`
	}
	json.Unmarshal(w.Body.Bytes(), &setup)
	if !setup.KeyEncrypted || setup.AuthorizedKeys != "added" || !strings.HasPrefix(setup.KeyFingerprint, "SHA256:") {
		t.Fatalf("setup result: %+v", setup)
	}
	saved, _ := db.GetSSHProfile(ctx, record.ID)
	var stored sshProfileConfig
	json.Unmarshal(saved.Config, &stored)
	keyPath := filepath.Join(appData, "keys", record.ID+"_ed25519")
	if stored.AuthMethod != "key" || stored.IdentityFile != keyPath || stored.Hostname != server.host || saved.Revision != record.Revision+1 {
		t.Fatalf("profile not switched to the app key: %+v rev %d", stored, saved.Revision)
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private key mode: %v %v", info, err)
	}
	if _, err := remotessh.LoadClientKey(keyPath, nil); !errors.Is(err, remotessh.ErrClientKeyLocked) {
		t.Fatalf("key file must not open without the vault passphrase: %v", err)
	}
	authorized, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if lines := strings.Split(strings.TrimSpace(string(authorized)), "\n"); len(lines) != 1 || !strings.HasSuffix(lines[0], " botsteam-"+record.ID) {
		t.Fatalf("authorized_keys: %q", authorized)
	}
	if info, _ := os.Stat(filepath.Join(home, ".ssh")); info.Mode().Perm() != 0700 {
		t.Fatalf(".ssh mode %v", info.Mode())
	}
	deadline := time.Now().Add(5 * time.Second)
	for vault.kinds()["ssh-password"] != "" || vault.kinds()["ssh-key-passphrase"] == "" {
		if time.Now().After(deadline) {
			t.Fatalf("vault after setup: %v", vault.kinds())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 4. Restart both Manager and the Go credential cache. A blocked desktop
	// vault must be reported as storage failure, not a wrong key passphrase.
	passwords := server.passwordOK.Load()
	disconnect()
	svc.Manager.Close()
	beforeKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	restoredOpts := svc.opts
	credentials = credentialhost.New()
	restoredOpts.Credentials = credentials
	svc, err = NewRemoteService(restoredOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Manager.Close()
	srv.ConfigureServices(Services{Remote: svc, DataDir: appData})
	if code, out := reconnect(project.ID); code != 502 || !strings.Contains(fmt.Sprint(out["error"]), "could not be read") || strings.Contains(fmt.Sprint(out["error"]), "passphrase rejected") {
		t.Fatalf("vault failure was misreported: %d %v", code, out)
	}
	// Simulate allowing Keychain access: only the desktop's persisted records
	// survive, never the previous backend's in-memory credentials.
	persisted := vault
	vault = startFakeVault(t, credentials)
	persisted.mu.Lock()
	vault.mu.Lock()
	for scope, secret := range persisted.saved {
		vault.saved[scope] = secret
	}
	vault.mu.Unlock()
	persisted.mu.Unlock()
	if code, out := reconnect(project.ID); code != 200 || out["status"] != "ready" {
		t.Fatalf("key reconnect: %d %v", code, out)
	}
	if server.passwordOK.Load() != passwords || server.publicKeyOK.Load() < 2 {
		t.Fatalf("expected key-only login: password=%d key=%d", server.passwordOK.Load(), server.publicKeyOK.Load())
	}
	afterKey, err := os.ReadFile(keyPath)
	if err != nil || !bytes.Equal(beforeKey, afterKey) {
		t.Fatal("vault failure/recovery changed the existing private key")
	}

	// 5. UI reads stay offline; task execution reconnects by itself.
	disconnect()
	if _, err = svc.Workspace(ctx, project.Workspace); !errors.Is(err, remotessh.ErrOffline) {
		t.Fatalf("plain read must not reconnect: %v", err)
	}
	workspace, err := svc.Workspace(WithReconnect(ctx), project.Workspace)
	if err != nil {
		t.Fatalf("task reconnect: %v", err)
	}
	if entries, err := workspace.List(ctx, ""); err != nil || entries == nil {
		t.Fatalf("list after auto reconnect: %v", err)
	}
	if n := trustPrompts.Load(); n != 1 {
		t.Fatalf("host trust was asked %d times; reconnects must reuse the pinned key", n)
	}
	// Setting up again is refused: the profile already uses a key.
	w = httptest.NewRecorder()
	id, _ = readyID()
	svc.mu.Lock()
	svc.profiles[id] = profile
	svc.mu.Unlock()
	request = httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"profile_id":%q,"profile_revision":%d}`, record.ID, saved.Revision)))
	request.SetPathValue("id", id)
	srv.handleSSHSetupKey(w, request)
	if w.Code != 409 {
		t.Fatalf("second setup: %d %s", w.Code, w.Body)
	}
	authorized2, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if !bytes.Equal(authorized, authorized2) {
		t.Fatal("authorized_keys changed after a refused setup")
	}

	// 6. An App update ships a new helper. Continuing an old conversation
	// (task execution) upgrades it beside the earlier release, no prompt.
	releases := func() []string {
		t.Helper()
		entries, err := os.ReadDir(private)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "release-") {
				out = append(out, entry.Name())
			}
		}
		return out
	}
	before := releases()
	if len(before) != 1 {
		t.Fatalf("expected one installed release before the update: %v", before)
	}
	shipHelper := func(text string) {
		t.Helper()
		body := []byte(text)
		os.WriteFile(filepath.Join(assets, "helper"), body, 0600)
		sum := sha256.Sum256(body)
		manifest, _ := json.Marshal(map[string]any{"protocol_major": remotessh.ProtocolMajor, "assets": []remotessh.HelperAsset{{OS: runtime.GOOS, Arch: runtime.GOARCH, File: "helper", Bytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}}})
		os.WriteFile(filepath.Join(assets, "manifest.json"), manifest, 0600)
	}
	shipHelper("fixture helper, next App version")
	disconnect()
	if _, err = svc.Workspace(WithReconnect(ctx), project.Workspace); err != nil {
		t.Fatalf("continuing after an App update must upgrade the helper and reconnect: %v", err)
	}
	after := releases()
	if len(after) != 2 || !slices.Contains(after, before[0]) {
		t.Fatalf("upgrade must add a release beside the old one: before %v after %v", before, after)
	}
	if n := trustPrompts.Load(); n != 1 {
		t.Fatalf("an upgrade must not ask host trust again: %d", n)
	}

	// 7. A first install (the private directory is gone) still needs the user.
	shipHelper("fixture helper, a later App version")
	disconnect()
	if err = os.RemoveAll(private); err != nil {
		t.Fatal(err)
	}
	svc.reconnect.mu.Lock()
	clear(svc.reconnect.failed)
	svc.reconnect.mu.Unlock()
	_, err = svc.Workspace(WithReconnect(ctx), project.Workspace)
	var decision *reconnectDecision
	if !errors.As(err, &decision) || decision.Stage != "awaiting_install" {
		t.Fatalf("a first install must not be approved automatically: %v", err)
	}
	if _, statErr := os.Stat(private); !os.IsNotExist(statErr) {
		t.Fatal("nothing may be created on the host before the user approves a first install")
	}
}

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
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// An ephemeral loopback SSH/SFTP server executes the real helper in-process.
// Only the asset executable dispatch is substituted; tool protocol, filesystem
// executor and supervised Shell are real. No external SSH/model service is used.
func localToolSSH(t *testing.T) (string, int) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) != "test-password" {
			return nil, fmt.Errorf("denied")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var clients []*ssh.ServerConn
	t.Cleanup(func() {
		cancel()
		listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range clients {
			c.Close()
		}
	})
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
				mu.Lock()
				clients = append(clients, server)
				mu.Unlock()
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
							switch request.Type {
							case "subsystem":
								var p struct{ Name string }
								ssh.Unmarshal(request.Payload, &p)
								if p.Name != "sftp" {
									request.Reply(false, nil)
									continue
								}
								request.Reply(true, nil)
								server, err := sftp.NewServer(ch)
								if err == nil {
									server.Serve()
									server.Close()
								}
								return
							case "exec":
								var p struct{ Command string }
								ssh.Unmarshal(request.Payload, &p)
								match := regexp.MustCompile(`^exec '([^']+)/botsteam-remote' serve --install '([^']+)' --nonce ([a-f0-9]{48})$`).FindStringSubmatch(p.Command)
								if len(match) != 4 || match[1] != match[2] {
									request.Reply(false, nil)
									return
								}
								request.Reply(true, nil)
								err := remotessh.ServeHelper(ctx, remotessh.HelperOptions{NativePath: match[2], Nonce: match[3], Stdin: ch, Stdout: ch})
								code := uint32(0)
								if err != nil {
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
	n, _ := strconv.Atoi(port)
	return host, n
}

type localAgentSSHFixture struct {
	dir, remoteRoot, private, id string
	svc                          *RemoteService
	profile                      remotessh.Profile
	db                           *store.Store
	project                      *core.Project
}

func newLocalAgentSSHFixture(t *testing.T) localAgentSSHFixture {
	t.Helper()
	dir := evalSymlinks(t, t.TempDir())
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	remoteRoot := filepath.Join(dir, "remote-project")
	os.Mkdir(remoteRoot, 0700)
	os.WriteFile(filepath.Join(remoteRoot, "input.txt"), []byte("remote-original\n"), 0600)
	private := filepath.Join(dir, "remote-runtime")
	assets := filepath.Join(dir, "assets")
	os.Mkdir(assets, 0700)
	payload := []byte("fixture helper dispatches ServeHelper in process")
	os.WriteFile(filepath.Join(assets, "helper"), payload, 0600)
	sum := sha256.Sum256(payload)
	manifest := map[string]any{"protocol_major": remotessh.ProtocolMajor, "assets": []remotessh.HelperAsset{{OS: runtime.GOOS, Arch: runtime.GOARCH, File: "helper", Bytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}}}
	data, _ := json.Marshal(manifest)
	os.WriteFile(filepath.Join(assets, "manifest.json"), data, 0600)
	host, port := localToolSSH(t)
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "trust.json"), AssetsDir: assets, SupportedTargets: map[string]bool{runtime.GOOS + "/" + runtime.GOARCH + ":posix": true}, OnTrust: func(context.Context, remotessh.TrustChallenge) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Manager.Close() })
	profile := remotessh.Profile{ID: "fixture", Hostname: host, Port: port, User: "fixture-user", OS: runtime.GOOS, Arch: runtime.GOARCH, Shell: "posix", InstallPath: private, SFTPPath: private}
	id, err := svc.Manager.Connect(context.Background(), profile, remotessh.Credentials{Password: []byte("test-password")})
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
			if plan, _ := json.Marshal(status.Install); strings.Contains(string(plan), `"pi_`) {
				t.Fatal("remote Pi download still required")
			}
			if err = svc.Manager.ApproveInstall(context.Background(), id, remotessh.InstallConsent{ManifestHash: status.Install.ManifestHash, Platform: status.Install.Platform}); err != nil {
				t.Fatal(err)
			}
		}
		if status.Stage == "ready" {
			break
		}
		if status.Stage == "error" || time.Now().After(deadline) {
			t.Fatalf("SSH setup: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	authority, _, _, err := svc.authorityOf(id)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := svc.Manager.Resolve(context.Background(), id, remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	project, _ := db.GetProject(context.Background(), "proj_botsteam")
	project.ID = "proj_ssh_fixture"
	project.RootPath = ""
	project.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: authority, OS: runtime.GOOS, Arch: runtime.GOARCH, PathFlavor: "posix", CanonicalRoot: ref.CanonicalRoot, RootIdentity: ref.RootIdentity}
	if err = db.UpsertProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	return localAgentSSHFixture{dir, remoteRoot, private, id, svc, profile, db, project}
}

func TestBundledPiLocalModelRemoteFilesAndBuildKeepKeysLocal(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	f := newLocalAgentSSHFixture(t)
	dir, remoteRoot, private, id := f.dir, f.remoteRoot, f.private, f.id
	svc, profile, db, project := f.svc, f.profile, f.db, f.project
	authority, ref := project.Workspace.AuthorityID, project.Workspace
	var calls atomic.Int32
	var correctKey atomic.Bool
	var sawRemote atomic.Bool
	var fenceBeforeTools atomic.Bool
	var sawUploadPath atomic.Bool
	uploadPath := core.AttachmentUploadDir + "/direct-bot_frontend/firmware.bin"
	fixtureKey := "local-only-fixture-key-no-billing"
	const searchKey = "brave-host-only-fixture-key"
	var sawSearchResult atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+fixtureKey {
			correctKey.Store(true)
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		messages, _ := json.Marshal(body["messages"])
		if strings.Contains(string(messages), searchKey) {
			t.Error("search key reached model messages")
		}
		if strings.Contains(string(messages), "https://go.dev/doc/") {
			sawSearchResult.Store(true)
		}
		if schema, _ := json.Marshal(body["tools"]); !strings.Contains(string(schema), `"name":"web_search"`) || !strings.Contains(string(schema), `"name":"web_fetch"`) {
			t.Error("web search or fetch missing from SSH tool schema")
		}
		if schema, _ := json.Marshal(body["tools"]); !strings.Contains(string(schema), `"name":"tool_search"`) {
			t.Error("tool_search missing from default SSH deferred tool schema")
		}
		if n := calls.Load(); n == 0 {
			if schema, _ := json.Marshal(body["tools"]); strings.Contains(string(schema), `"name":"code_query"`) {
				t.Error("built-in code_query should be deferred on the initial default SSH tool schema")
			}
		} else if schema, _ := json.Marshal(body["tools"]); !strings.Contains(string(schema), `"name":"code_query"`) {
			t.Error("built-in code_query missing after tool_search discovery")
		}
		if list, ok := body["messages"].([]any); ok {
			for _, raw := range list {
				if message, ok := raw.(map[string]any); ok && message["role"] == "tool" {
					t.Logf("tool result: %v", message["content"])
				}
			}
		}
		if strings.Contains(string(messages), "remote-original") {
			sawRemote.Store(true)
		}
		n := calls.Add(1)
		if n == 1 && strings.Contains(string(messages), uploadPath) {
			sawUploadPath.Store(true)
		}
		if n == 1 {
			rows, err := db.ListRemoteExecutions(context.Background(), authority)
			started := false
			filepath.Walk(private, func(_ string, info os.FileInfo, err error) error {
				if err == nil && info.IsDir() && strings.HasPrefix(info.Name(), "tools-") {
					started = true
				}
				return nil
			})
			fenceBeforeTools.Store(err == nil && len(rows) == 1 && rows[0].State == "running" && !started)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "ssh-fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		tools := []struct{ name, args string }{{"tool_search", `{"query":"code_query"}`}, {"web_search", `{"query":"Go documentation"}`}, {"read", `{"path":"input.txt"}`}, {"edit", `{"path":"input.txt","edits":[{"oldText":"remote-original","newText":"remote-edited"}]}`}, {"bash", `{"command":"cat input.txt > build-artifact.txt; printf 'remote-build-ok'; test -z \"${CPA_API_KEY-}\"; test -z \"${BOTSTEAM_RUN_TOKEN-}\"","timeout":30}`}}
		if n <= int32(len(tools)) {
			tool := tools[n-1]
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("ssh-%d", n), "type": "function", "function": map[string]any{"name": tool.name, "arguments": tool.args}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": "Remote build finished."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	agent := filepath.Join(dir, "agent")
	os.Mkdir(agent, 0700)
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "apiKey": fixtureKey, "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	data, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), data, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	emp, _ := db.GetEmployee(context.Background(), "bot_frontend")
	emp.ProviderID = "offline"
	emp.ModelID = "m"
	emp.ThinkingLevel = "off"
	emp.AutoCompact = false
	emp.ToolCapabilities = []string{"files", "shell"} // no browser capability required for web_search
	db.UpsertEmployee(context.Background(), emp)
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: project.ID, Root: permissions.RemoteRootKey(authority, ref.RootIdentity), Capabilities: []string{"file_write", "shell", "network"}}); err != nil {
		t.Fatal(err)
	}
	var srv *Server
	var bridgeURL string
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, SessionDir: filepath.Join(dir, "sessions"), RemoteWorkspace: svc.Workspace, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		return srv.PrepareRemoteRun(ctx, task, p, emp, runID, bridgeURL+"/api/runtime")
	}})
	defer eng.Close(context.Background())
	srv = NewServer(db, eng, nil, remoteRoot)
	srv.ConfigureServices(Services{Remote: svc, Permissions: broker, ExtensionPath: extension, DataDir: filepath.Join(dir, "app-private")})
	if err := saveWebSearchConfig(srv.webSearchConfigPath(), webSearchConfig{Provider: searchBrave, APIKey: searchKey}); err != nil {
		t.Fatal(err)
	}
	srv.webSearchHTTP = newWebSearchHTTP()
	srv.webSearchHTTP.Transport = searchFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.search.brave.com" || r.URL.Path != "/res/v1/web/search" || r.URL.Query().Get("q") != "Go documentation" || r.Header.Get("X-Subscription-Token") != searchKey {
			t.Error("unexpected host-side Brave Search request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"type":"search","web":{"results":[{"title":"Go docs","url":"https://go.dev/doc/"}]}}`))}, nil
	})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A local attachment of several helper chunks is saved into the SSH project.
	firmware := bytes.Repeat([]byte{0, 0xfe, 'F', 'W', 0x0a}, remotessh.MaxChunkBytes/2)
	attachment, err := db.CreateAttachment(ctx, core.AttachmentScope{ProjectID: project.ID, Channel: core.ChannelDirect, EmployeeID: emp.ID}, "firmware.bin", firmware)
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Edit and build remotely", AttachmentIDs: []string{attachment.ID}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		current, _ := db.GetTask(ctx, task.ID)
		if current != nil && store.Terminal(current.Status) {
			task = current
			break
		}
		if ctx.Err() != nil {
			t.Fatal("task did not settle", ctx.Err())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task.Status != core.TaskCompleted || !correctKey.Load() || !sawRemote.Load() || !sawSearchResult.Load() || calls.Load() != 6 {
		events, _ := db.ListEvents(context.Background(), task.ID, 0, 100)
		t.Fatalf("status=%s summary=%s key=%v remote=%v calls=%d events=%+v", task.Status, task.ResultSummary, correctKey.Load(), sawRemote.Load(), calls.Load(), events)
	}
	if saved, err := os.ReadFile(filepath.Join(remoteRoot, uploadPath)); err != nil || !bytes.Equal(saved, firmware) || !sawUploadPath.Load() {
		t.Fatalf("attachment not saved into the SSH project (prompt path seen=%v): %v", sawUploadPath.Load(), err)
	}
	if len(task.Attachments) != 1 || task.Attachments[0].WorkspacePath != uploadPath {
		t.Fatalf("SSH workspace path not recorded: %+v", task.Attachments)
	}
	artifact, err := os.ReadFile(filepath.Join(remoteRoot, "build-artifact.txt"))
	if err != nil || string(artifact) != "remote-edited\n" {
		t.Fatalf("remote artifact=%q %v", artifact, err)
	}
	filepath.Walk(private, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			data, _ := os.ReadFile(p)
			if strings.Contains(string(data), fixtureKey) || strings.Contains(string(data), model.URL) || strings.Contains(string(data), searchKey) {
				t.Errorf("local Provider reached remote file %s", p)
			}
		}
		return err
	})
	rows, _ := db.ListRemoteExecutions(context.Background(), authority)
	args, _ := json.Marshal(map[string]string{"task_id": task.ID})
	v, err := eng.RuntimeTool(ctx, task.ID, "task_result", args)
	if err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(v.(map[string]any)["command_evidence"])
	run, err := db.GetLatestRunByTask(ctx, task.ID)
	if err != nil || run == nil || !strings.Contains(string(receipt), `"run_id":"`+run.ID+`"`) || !strings.Contains(string(receipt), `"transport":"ssh"`) || !strings.Contains(string(receipt), `"exit_code":0`) || strings.Contains(string(receipt), "BOTSTEAM_RUN_TOKEN") || strings.Contains(string(receipt), "remote-build-ok") || strings.Contains(string(receipt), "wall_time_seconds") {
		t.Fatalf("SSH command receipt missing or unsafe: %s", receipt)
	}
	// The SSH edit published through the remote CAS keeps the same private,
	// changed-lines-only receipt as a local edit (turn diff review).
	patchReq := httptest.NewRequest("GET", "/?project_id="+project.ID+"&path=input.txt", nil)
	patchReq.SetPathValue("id", task.ID)
	patchRes := httptest.NewRecorder()
	srv.handleTurnPatch(patchRes, patchReq)
	if body := patchRes.Body.String(); patchRes.Code != 200 || !strings.Contains(body, `"tool":"edit"`) || !strings.Contains(body, `{"kind":"-","number":1,"text":"remote-original\n"}`) || !strings.Contains(body, `{"kind":"+","number":1,"text":"remote-edited\n"}`) {
		t.Fatalf("SSH edit receipt missing: %d %s", patchRes.Code, body)
	}
	for _, row := range rows {
		if row.State != "cleaned" {
			t.Fatalf("cleanup not proven: %+v", row)
		}
	}
	if !fenceBeforeTools.Load() {
		t.Fatal("tool session started before its durable execution fence")
	}
	var history int
	filepath.Walk(filepath.Join(dir, "sessions"), func(_ string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(info.Name(), ".jsonl") {
			history++
		}
		return nil
	})
	if history == 0 {
		t.Fatal("SSH agent history was not stored locally")
	}
	// A genuine reconnect must not move an old Run's file calls to the new peer.
	probeCtx, probeCancel := context.WithCancel(context.Background())
	defer probeCancel()
	oldSetup, err := srv.PrepareRemoteRun(probeCtx, task, project, emp, "run-stale-files", bridgeURL+"/api/runtime")
	if err != nil {
		t.Fatal(err)
	}
	defer oldSetup.Cleanup()
	oldRun, err := broker.Lookup(oldSetup.Env["BOTSTEAM_RUN_TOKEN"])
	if err != nil {
		t.Fatal(err)
	}
	oldStatus, _ := svc.Manager.Status(id)
	_ = svc.Manager.Disconnect(context.Background(), id, oldStatus.Epoch, true)
	newID, err := svc.Manager.Connect(context.Background(), profile, remotessh.Credentials{Password: []byte("test-password")})
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.profiles[newID] = profile
	svc.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		state, _ := svc.Manager.Status(newID)
		if state.Stage == "ready" {
			break
		}
		if state.Stage == "error" || time.Now().After(deadline) {
			t.Fatalf("reconnect: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, err := svc.Workspace(context.Background(), project.Workspace)
	if err != nil {
		t.Fatal("replacement must be readable", err)
	}
	current.Close()
	stale := httptest.NewRecorder()
	srv.serveRuntime(stale, httptest.NewRequest("POST", "/api/runtime/file", strings.NewReader(`{"name":"write","call_id":"stale","args":{"path":"stale-write.txt","content":"forbidden"}}`)), oldRun)
	if stale.Code == 200 {
		t.Fatal("old Run followed replacement connection")
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "stale-write.txt")); !os.IsNotExist(err) {
		t.Fatal("stale Run wrote after reconnect")
	}

	// Older UI cannot opt back into Provider transfer: the route no longer exists.
	response := httptest.NewRecorder()
	srv.mux.ServeHTTP(response, httptest.NewRequest("POST", "/api/ssh/connections/"+id+"/provider-consent", strings.NewReader(`{}`)))
	if response.Code < 400 {
		t.Fatalf("legacy Provider disclosure route still answers: %d", response.Code)
	}
}

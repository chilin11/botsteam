//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Opt-in acceptance of the legacy remote-Pi path on the native host it runs on
// (darwin/arm64 directly, Linux in a container): the product's own install()
// verifies the pinned official archive, extracts it, probes --version and RPC,
// then start() launches that Pi with the pinned remote control.ts and must see
// its startup marker, and stop() must return a confirmed cleanup receipt.
//
//	BOTSTEAM_LEGACY_PI_ARCHIVE=/path/pi-linux-arm64.tar.gz go test -run TestLegacyRemotePiAcceptance ./internal/remotessh
//
// No provider, prompt or network is used.
func TestLegacyRemotePiAcceptance(t *testing.T) {
	archive := os.Getenv("BOTSTEAM_LEGACY_PI_ARCHIVE")
	if archive == "" {
		t.Skip("set BOTSTEAM_LEGACY_PI_ARCHIVE to the official pinned asset for this OS/arch")
	}
	want, err := piAsset(runtime.GOOS + "/" + runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	private, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.Chmod(private, 0o700); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(private, "release-accept")
	if err := os.Mkdir(release, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, want.Name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	h := &helperServer{path: release, private: private, instance: "accept", epoch: 1, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
	a, b := io.Pipe()
	c, d := io.Pipe()
	h.peer = newPeer(ctx, a, d, 1, func() { a.Close(); d.Close() }, h.handle, nil)
	client := newPeer(ctx, c, b, 1, func() { c.Close(); b.Close() }, nil, func(frame) error { return nil })
	t.Cleanup(func() {
		client.fail(context.Canceled)
		h.peer.fail(context.Canceled)
		for _, w := range h.workspaces {
			w.Close()
		}
	})

	started := time.Now()
	if err := h.install(ctx, installRequest{Asset: want, ManifestHash: strings.Repeat("a", 64)}); err != nil {
		t.Fatalf("install (verify/extract/version/RPC probe) failed: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(release, "ready.json"))
	if err != nil || !strings.Contains(string(marker), `"pi":"`+PiVersion+`"`) {
		t.Fatalf("ready marker: %s %v", marker, err)
	}
	t.Logf("install+probes for %s/%s Pi %s took %s", runtime.GOOS, runtime.GOARCH, PiVersion, time.Since(started).Round(time.Millisecond))

	var ref WorkspaceRef
	if err := client.call(ctx, "", "resolve", struct{ Path string }{root}, &ref); err != nil {
		t.Fatal(err)
	}
	ref.AuthorityID = "accept"
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"fixture": map[string]any{"api": "openai-completions", "baseUrl": "http://127.0.0.1:9/v1", "apiKey": "unused", "models": []any{map[string]any{"id": "m", "contextWindow": 32768, "maxTokens": 1024}}}}})
	extension := RemoteControlExtension()
	tools := []string{"read", "write", "edit", "ls", "bash", "todo_write"}
	started = time.Now()
	run, err := h.start(ctx, StartRequest{RunHandle: "run-accept", RunNonce: strings.Repeat("b", 48), Workspace: ref, SystemPrompt: "Legacy remote acceptance; no model requests.", ProviderID: "fixture", ModelID: "m", Env: map[string]string{}, AgentSettings: models, Extension: extension, ExtensionSHA256: RemoteControlExtensionSHA256(), AllowedTools: tools})
	if err != nil {
		t.Fatalf("start with pinned remote control.ts: %v", err)
	}
	t.Logf("extension startup probe confirmed in %s", time.Since(started).Round(time.Millisecond))
	stop, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	receipt, err := run.stop(stop)
	if err != nil || receipt.Cleanup != "confirmed" || receipt.RunNonce != strings.Repeat("b", 48) {
		t.Fatalf("cleanup receipt: %+v %v", receipt, err)
	}
}

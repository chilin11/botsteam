package piruntime

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The bundled engine is pinned, so a Run must not contact pi.dev (or any other
// host) by itself. A recording proxy sees every outbound request Pi attempts.
func TestBundledPiMakesNoRequestOfItsOwn(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled platform Pi unavailable")
	}
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	requests := make(chan string, 16)
	go func() {
		for {
			conn, err := proxy.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			_ = conn.Close()
			select {
			case requests <- line:
			default:
			}
		}
	}()
	dir := t.TempDir()
	// A built-in provider with a key is what makes Pi look for a newer catalog.
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"openai":{"type":"api_key","key":"local-no-inference"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"BOTSTEAM_BRIDGE_URL": "http://127.0.0.1:1/api/runtime", "BOTSTEAM_RUN_TOKEN": "fixture", "NO_PROXY": "127.0.0.1", "no_proxy": "127.0.0.1", "PI_OFFLINE": ""}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		env[name] = "http://" + proxy.Addr().String()
	}
	client, err := NewClient(Config{PiPath: pi, AgentDir: dir, WorkDir: t.TempDir(), ExtensionPath: extension, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.GetState(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-requests:
		t.Fatalf("Pi contacted the network by itself: %q", line)
	case <-time.After(2 * time.Second):
	}
}

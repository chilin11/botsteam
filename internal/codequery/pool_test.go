package codequery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/codeindex"
)

func fakeGoplsPoolBin(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake gopls requires unix")
	}
	binDir := t.TempDir()
	script := `#!/bin/sh
pid=$$
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}\n'
      ;;
    *'"method":"notifications/initialized"'*)
      ;;
    *'"query":"hang"'*)
      sleep 30
      ;;
    *'"method":"tools/call"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":false,"content":[{"type":"text","text":"pid=%s id=%s"}]}}\n' "$id" "$pid" "$id"
      ;;
  esac
done
`
	p := filepath.Join(binDir, "gopls")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func TestPoolReuseIsolationCancelAndIdleEvict(t *testing.T) {
	binDir := fakeGoplsPoolBin(t)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/p\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := NewPool(4, 150*time.Millisecond)
	defer pool.Close()

	s1 := PoolScope{ProjectID: "p1", PermissionScope: "read", ExecutionGeneration: "g1"}
	s2 := PoolScope{ProjectID: "p1", PermissionScope: "write", ExecutionGeneration: "g1"}

	r1, err := pool.Run(context.Background(), s1, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"alpha"}`)})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := pool.Run(context.Background(), s1, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"beta"}`)})
	if err != nil {
		t.Fatal(err)
	}
	pid1 := strings.Fields(r1.Text)[0]
	pid2 := strings.Fields(r2.Text)[0]
	if r1.PoolReused == nil || *r1.PoolReused || r2.PoolReused == nil || !*r2.PoolReused {
		t.Fatal("missing or incorrect pool reuse signal")
	}
	if pid1 != pid2 || !strings.Contains(r1.Text, "id=2") || !strings.Contains(r2.Text, "id=3") {
		t.Fatalf("expected same-scope reuse with incrementing IDs, got r1=%q r2=%q", r1.Text, r2.Text)
	}

	// Different permission scope MUST launch a separate server.
	r3, err := pool.Run(context.Background(), s2, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"gamma"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Fields(r3.Text)[0] == pid1 {
		t.Fatalf("different scope reused server: r1=%q r3=%q", r1.Text, r3.Text)
	}

	// Cancellation destroys the server; next call gets a fresh PID.
	cctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := pool.Run(cctx, s1, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"hang"}`)}); err == nil {
		t.Fatal("expected cancellation error on hanging server")
	}
	r4, err := pool.Run(context.Background(), s1, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"after"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Fields(r4.Text)[0] == pid1 {
		t.Fatalf("expected fresh server after cancellation, got same pid %q", r4.Text)
	}

	// Idle eviction tears down server after TTL.
	time.Sleep(260 * time.Millisecond)
	r5, err := pool.Run(context.Background(), s1, proj, Request{Operation: "go_search", Args: json.RawMessage(`{"query":"after-idle"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Fields(r5.Text)[0] == strings.Fields(r4.Text)[0] {
		t.Fatalf("expected fresh server after idle eviction, got %q vs %q", r4.Text, r5.Text)
	}
}

func TestRunBuiltinSymbol(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc Hello() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	res, err := RunBuiltinSymbol(context.Background(), nil, codeindex.Workspace{FS: codeindex.RootFS(root)}, json.RawMessage(`{"file":"main.go","symbols":["Hello"],"include_callees":true}`))
	if err != nil || len(res.Symbols) != 1 || res.Symbols[0].Name != "Hello" {
		t.Fatalf("unexpected builtin symbol result: err=%v res=%+v", err, res)
	}
	for _, raw := range []string{`{"symbol":"Hello"}`, `{"symbols":["Hello"],"query":"Hello"}`, `{"symbols":["Hello"]} {}`} {
		if _, err := RunBuiltinSymbol(context.Background(), nil, codeindex.Workspace{FS: codeindex.RootFS(root)}, json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid read_symbol arguments: %s", raw)
		}
	}
}

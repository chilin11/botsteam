//go:build linux || darwin

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"botsteam/internal/process"
)

const lazyInitialize = `{"protocolVersion":"2025-03-26","serverInfo":{"name":"notes","version":"1"},"capabilities":{"tools":{}}}`
const lazyCatalog = `{"initialize":` + lazyInitialize + `,"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}`

func TestLazyServerFixture(t *testing.T) {
	path := os.Getenv("MCP_TEST_RECORD")
	if path == "" {
		return
	}
	if os.Getenv(mcpCatalogEnv) != "" {
		os.Exit(8)
	}
	if required := os.Getenv("MCP_EXPECT_CWD"); required != "" {
		expected, err := os.Stat(required)
		actual, wdErr := os.Stat(".")
		if err != nil || wdErr != nil || !os.SameFile(expected, actual) {
			os.Exit(9)
		}
	}
	signal.Ignore(syscall.SIGTERM)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(3)
	}
	fmt.Fprintln(file, os.Getpid())
	sc := bufio.NewScanner(os.Stdin)
	initialized := false
	handshake := false
	for sc.Scan() {
		var m wireMessage
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			os.Exit(4)
		}
		switch m.Method {
		case "initialize":
			if handshake {
				os.Exit(5)
			}
			handshake = true
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", m.ID, lazyInitialize)
		case "notifications/initialized":
			initialized = handshake
		case "tools/call":
			if !initialized {
				os.Exit(6)
			}
			if string(m.ID) == "3" {
				fmt.Println(`{"jsonrpc":"2.0","id":3,"result":{"echo":"ok"}}`)
			} else {
				fmt.Printf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"pending":%s}}`+"\n", m.ID)
			}
		default:
			os.Exit(7)
		}
	}
	for {
		time.Sleep(time.Hour)
	}
}

type lazyLines chan string

func (l lazyLines) Write(p []byte) (int, error) { l <- string(p); return len(p), nil }

func TestLazyStdioHandshakeCallAndShutdown(t *testing.T) {
	snapshot := json.RawMessage(`{"mcpServers":{"notes":{"type":"stdio","command":"notes"},"botsteam_tools":{"type":"stdio","command":"reserved"}},"botsteamCatalogs":{"notes":` + lazyCatalog + `}}`)
	servers := projectMCPServers(snapshot)
	if len(servers) != 1 || servers[0].Args[0] != mcpLazyCommand || strings.Contains(strings.Join(servers[0].Args, " "), "inputSchema") {
		t.Fatal("incorrect lazy binding")
	}
	var catalog mcpCatalog
	if json.Unmarshal([]byte(envMap(servers[0].Env)[mcpCatalogEnv]), &catalog) != nil {
		t.Fatal("missing private catalog")
	}
	for _, mode := range []string{"unused", "eof", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			marker := filepath.Join(t.TempDir(), "started")
			t.Setenv("MCP_TEST_RECORD", marker)
			r, w := io.Pipe()
			defer r.Close()
			defer w.Close()
			lines := make(lazyLines, 12)
			done := make(chan error, 1)
			go func() {
				done <- relayStdio(ctx, r, lines, catalog, []string{os.Args[0], "-test.run=^TestLazyServerFixture$"})
			}()
			send := func(id, method string) {
				t.Helper()
				frame := wireMessage{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: json.RawMessage(`{"name":"echo"}`)}
				if id == "" {
					frame.ID = nil
				}
				if err := json.NewEncoder(w).Encode(frame); err != nil {
					t.Fatal(err)
				}
			}
			receive := func() wireMessage {
				t.Helper()
				select {
				case line := <-lines:
					var m wireMessage
					if json.Unmarshal([]byte(line), &m) != nil {
						t.Fatal("invalid JSON-RPC response")
					}
					return m
				case <-time.After(5 * time.Second):
					t.Fatal("RPC hung")
				}
				return wireMessage{}
			}
			send("1", "initialize")
			if m := receive(); string(m.Result) != lazyInitialize {
				t.Fatal("bad initialize")
			}
			send("", "notifications/initialized")
			send("2", "tools/list")
			if m := receive(); !strings.Contains(string(m.Result), "echo") {
				t.Fatal("tools/list failed")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("server started during discovery")
			}
			var pid int
			if mode != "unused" {
				send("3", "tools/call")
				send(`"later"`, "tools/call")
				send("5", "tools/call")
				if m := receive(); string(m.Result) != `{"echo":"ok"}` {
					t.Fatal("call not forwarded", m)
				}
				for range 2 {
					if m := receive(); m.Method != "notifications/progress" {
						t.Fatal("upstream call missing")
					}
				}
				data, err := os.ReadFile(marker)
				if err != nil || len(strings.Fields(string(data))) != 1 {
					t.Fatal("expected one server", err)
				}
				if _, err = fmt.Sscan(string(data), &pid); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "cancel" {
				cancel()
			} else {
				w.Close()
			}
			if mode != "unused" {
				pending := map[string]bool{`"later"`: true, "5": true}
				for range 2 {
					m := receive()
					if !pending[string(m.ID)] || m.Error == nil || m.Error.Code != -32000 {
						t.Fatalf("pending request not rejected: %+v", m)
					}
					delete(pending, string(m.ID))
				}
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(7 * time.Second):
				t.Fatal("shutdown hung")
			}
			if pid > 0 && syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Fatal("server still present after relay returned")
			}
		})
	}
}

func TestLazyHelperRunTermination(t *testing.T) {
	if cwd := os.Getenv("MCP_EXPECT_CWD"); cwd != "" {
		handled, err := HelperMain([]string{os.Args[0], mcpLazyCommand, cwd, os.Args[0], "-test.run=^TestLazyServerFixture$"}, os.Stdin, os.Stdout)
		if !handled || err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	root := t.TempDir()
	marker := filepath.Join(root, "started")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLazyHelperRunTermination$")
	cmd.Env = append(os.Environ(), "MCP_EXPECT_CWD="+root, "MCP_TEST_RECORD="+marker, mcpCatalogEnv+"="+lazyCatalog)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	lines := make(lazyLines, 12)
	cmd.Stdout = lines
	sup, err := process.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer sup.Stop(context.Background())
	_, err = io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"echo"}}
`)
	if err != nil {
		t.Fatal(err)
	}
	var received string
	for !strings.Contains(received, "notifications/progress") {
		select {
		case line := <-lines:
			received += line
		case <-sup.Done():
			t.Fatal("helper failed during handshake")
		case <-time.After(5 * time.Second):
			t.Fatal("lazy call did not reach child")
		}
	}
	raw, err := os.ReadFile(marker)
	var pid int
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Sscan(string(raw), &pid); err != nil {
		t.Fatal(err)
	}
	if err = sup.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(lines)
	for line := range lines {
		received += line
	}
	if !strings.Contains(received, `"code":-32000`) {
		t.Fatal("missing shutdown response")
	}
	if syscall.Kill(pid, 0) != syscall.ESRCH {
		t.Fatal("nested command outlived Run")
	}
}

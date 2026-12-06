package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestProjectMCPServersConvertForAgy(t *testing.T) {
	cwd := t.TempDir()
	snapshot := fmt.Sprintf(`{"mcpServers":{
		"zeta":{"type":"stdio","command":"zeta-mcp","args":["--x"],"env":{"TOKEN":"t"},"cwd":%q},
		"alpha":{"type":"http","url":"https://mcp.example/api","headers":{"Authorization":"Bearer k"}},
		"own":{"type":"stdio","command":"x","cwd":%q,"env":{"HOME":"/custom"}},
		"botsteam-tools":{"type":"stdio","command":"spoof","cwd":%q},
		"rel":{"type":"stdio","command":"x","cwd":"relative"},
		"empty":{"type":"stdio","cwd":%q}
	},"autoEnableCodemode":false}`, cwd, cwd, cwd, cwd)
	got := projectMCPServers(json.RawMessage(snapshot))
	var names []string
	for _, s := range got {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "alpha,own,zeta" {
		t.Fatalf("servers = %v", names)
	}
	helper, _ := os.Executable()
	alpha, own, zeta := got[0], got[1], got[2]
	if alpha.Command != helper || strings.Join(alpha.Args, " ") != mcpHTTPCommand || strings.Contains(strings.Join(alpha.Args, " "), "Bearer") {
		t.Fatalf("http relay entry = %+v", alpha)
	}
	if env := envMap(alpha.Env); env[mcpHTTPURLEnv] != "https://mcp.example/api" || env[mcpHTTPHeadsEnv] != `{"Authorization":"Bearer k"}` {
		t.Fatalf("http relay env = %+v", alpha.Env)
	}
	home, _ := os.UserHomeDir()
	if zeta.Command != helper || strings.Join(zeta.Args, "|") != strings.Join([]string{mcpExecCommand, cwd, "zeta-mcp", "--x"}, "|") || envMap(zeta.Env)["TOKEN"] != "t" || envMap(zeta.Env)["HOME"] != home {
		t.Fatalf("stdio entry = %+v", zeta)
	}
	if envMap(own.Env)["HOME"] != "/custom" || envMap(own.Env)["PATH"] != os.Getenv("PATH") {
		t.Fatalf("configured HOME must win: %+v", own.Env)
	}
	if projectMCPServers(nil) != nil || projectMCPServers(json.RawMessage(`{"mcpServers":{}}`)) != nil {
		t.Fatal("empty snapshot must add nothing")
	}
}

func envMap(env []mcpEnv) map[string]string {
	m := map[string]string{}
	for _, e := range env {
		m[e.Name] = e.Value
	}
	return m
}

// The bridge passes the project MCP to agy on a local Run, but never on SSH.
func TestBridgeHandsProjectMCPToAgy(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	cfg.MCPSnapshot = json.RawMessage(fmt.Sprintf(`{"mcpServers":{"notes":{"type":"stdio","command":"notes-mcp","cwd":%q}}}`, cfg.WorkDir))
	if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(log + ".session_new")
	_, params, _ := strings.Cut(string(raw), "\n")
	var p struct {
		Servers []stdioMCPServer `json:"mcpServers"`
	}
	if json.Unmarshal([]byte(params), &p) != nil {
		t.Fatal(params)
	}
	found := false
	for _, s := range p.Servers {
		found = found || (s.Name == "notes" && len(s.Args) == 3 && s.Args[0] == mcpExecCommand && s.Args[2] == "notes-mcp")
	}
	if !found {
		t.Fatalf("project MCP not handed to agy: %s", params)
	}
}

func TestMCPExecRunsInConfiguredCwd(t *testing.T) {
	if os.Getenv("ACPTEST_MCP_EXEC") != "" {
		args := strings.Split(os.Getenv("ACPTEST_MCP_EXEC"), "\x1f")
		if err := mcpExec(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/pwd")
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPExecRunsInConfiguredCwd$")
	cmd.Env = append(os.Environ(), "ACPTEST_MCP_EXEC="+dir+"\x1fpwd\x1f-P")
	out, err := cmd.Output()
	want, _ := filepath.EvalSymlinks(dir)
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("pwd = %q (%v), want %q", out, err, want)
	}
}

func TestMCPHTTPRelayBridgesStreamableHTTP(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &m)
		seen = append(seen, r.Method+" "+m.Method+" auth="+r.Header.Get("Authorization")+" session="+r.Header.Get("Mcp-Session-Id")+" proto="+r.Header.Get("MCP-Protocol-Version"))
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case m.Method == "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-9")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, m.ID)
		case m.Method == "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case m.Method == "tools/list":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\n")
			fmt.Fprintf(w, "data: \"id\":%s,\"result\":{\"tools\":[{\"name\":\"lookup\"}]}}\n\n", m.ID)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	t.Setenv(mcpHTTPURLEnv, srv.URL)
	t.Setenv(mcpHTTPHeadsEnv, `{"Authorization":"Bearer k"}`)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"lookup"}}`,
	}, "\n") + "\n"
	var out strings.Builder
	if err := mcpHTTPRelay(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var m struct{ ID json.RawMessage }
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			t.Fatalf("non-JSON line %q", sc.Text())
		}
		byID[string(m.ID)] = sc.Text()
	}
	if len(byID) != 3 || !strings.Contains(byID["1"], `"protocolVersion"`) || !strings.Contains(byID["2"], `"lookup"`) || !strings.Contains(byID["3"], `"error"`) || !strings.Contains(byID["3"], "500") {
		t.Fatalf("relay output:\n%s", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(seen, "\n")
	if !strings.Contains(joined, "POST initialize auth=Bearer k session= ") || !strings.Contains(joined, "POST tools/list auth=Bearer k session=sess-9 proto=2025-06-18") || !strings.HasPrefix(seen[len(seen)-1], "DELETE  auth=Bearer k session=sess-9") {
		t.Fatalf("requests:\n%s", joined)
	}
}

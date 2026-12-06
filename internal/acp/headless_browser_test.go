package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHeadlessBrowserOnlyUsesExplicitACPStdioServer(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if m.BrowserMode() != "" {
		t.Fatal("uninstalled ACP runtime advertised browser capability")
	}
	for _, tc := range []struct {
		method string
		on     bool
	}{{"new", true}, {"resume", true}, {"resume", false}} {
		p, err := m.start(ctx, cfg.WorkDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		b := bridge{m: m, cfg: cfg, proc: p}
		server := headlessMCP("/trusted/node", "/managed/package/cli.js", p.tmp)
		if tc.on {
			b.browser = &server
		} else {
			b.browserErr = errors.New("browser dependency missing")
		}
		err = b.openSession(ctx)
		stopErr := p.stop()
		if err != nil || stopErr != nil {
			t.Fatalf("%+v: open %v, stop %v", tc, err, stopErr)
		}
		raw, err := os.ReadFile(log + ".session_" + tc.method)
		if err != nil {
			t.Fatal(err)
		}
		_, payload, ok := bytes.Cut(raw, []byte("\n"))
		var req struct {
			Servers []stdioMCPServer `json:"mcpServers"`
			Meta    json.RawMessage  `json:"_meta"`
		}
		if !ok || json.Unmarshal(payload, &req) != nil || req.Servers == nil {
			t.Fatalf("invalid ACP request: %s", raw)
		}
		if tc.on {
			if !reflect.DeepEqual(req.Servers, []stdioMCPServer{server}) || !strings.Contains(string(req.Meta), "Do not use the native /browser") {
				t.Fatalf("headless run did not declare the fixed server and usage: %s", payload)
			}
		} else if len(req.Servers) != 0 || !strings.Contains(string(req.Meta), "browser dependency missing") || !strings.Contains(string(req.Meta), "do not use the native /browser") {
			t.Fatalf("unavailable browser did not preserve the text-only route: %s", payload)
		}
		if err = os.Remove(log + ".session_" + tc.method); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACPBrowserShortcutPreservesOtherRequests(t *testing.T) {
	for input, want := range map[string]string{
		"/browser 打开 https://example.org":      "Use the isolated headless browser for this request:\n打开 https://example.org",
		"  /browser\nClick it\n\nThen read it": "Use the isolated headless browser for this request:\nClick it\n\nThen read it",
		"/browser-settings":                    "/browser-settings",
		"Please document /browser":             "Please document /browser",
		"/compact":                             "/compact",
	} {
		if got := acpBrowserRequest(input); got != want {
			t.Errorf("%q: got %q; want %q", input, got, want)
		}
	}
}

func TestACPTransportCannotStartOrdinaryGemini(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	cfg.ProviderID, cfg.ModelID = "gemini", "gemini-b"
	if _, err := m.open(context.Background(), cfg, nil); err == nil || m.accountBusy() {
		t.Fatalf("ordinary Gemini entered the ACP transport: %v", err)
	}
	if _, err := os.Stat(log + ".session_new"); !os.IsNotExist(err) {
		t.Fatalf("ordinary Gemini started ACP: %v", err)
	}
}

func TestHeadlessDirUsesRootAcrossAccountHandles(t *testing.T) {
	m := NewManager(t.TempDir())
	useTestVault(m)
	a, err := m.CreateAccount("Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	h, err := m.AccountForAction(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.headlessDir() != m.headlessDir() {
		t.Fatalf("account handle headlessDir = %q, want root %q", h.headlessDir(), m.headlessDir())
	}
}

func TestHeadlessMCPTrimsHeavyCategories(t *testing.T) {
	srv := headlessMCP("/trusted/node", "/managed/cli.js", "/tmp/run")
	for _, want := range []string{
		"--headless", "--isolated", "--no-file-navigations", "--no-performance-crux",
		"--no-category-performance", "--no-category-emulation", "--no-category-memory", "--no-category-network",
	} {
		if !slices.Contains(srv.Args, want) {
			t.Fatalf("headlessMCP args missing %q: %v", want, srv.Args)
		}
	}
	if slices.Contains(srv.Args, "--slim") {
		t.Fatalf("headlessMCP must not enable --slim (breaks UID snapshot/click tools): %v", srv.Args)
	}
}

func TestACPBrowserAllowedRespectsBotCapabilities(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"nil env", nil, true},
		{"absent key", map[string]string{}, true},
		{"null json", map[string]string{"BOTSTEAM_TOOL_CAPABILITIES": "null"}, true},
		{"includes browser", map[string]string{"BOTSTEAM_TOOL_CAPABILITIES": `["files","shell","browser"]`}, true},
		{"excludes browser", map[string]string{"BOTSTEAM_TOOL_CAPABILITIES": `["files","shell"]`}, false},
		{"empty explicit list", map[string]string{"BOTSTEAM_TOOL_CAPABILITIES": `[]`}, false},
	}
	for _, tc := range cases {
		if got := acpBrowserAllowed(tc.env); got != tc.want {
			t.Errorf("%s: acpBrowserAllowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

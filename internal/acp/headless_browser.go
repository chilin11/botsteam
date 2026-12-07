package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/process"
	"botsteam/internal/safefile"
)

const (
	headlessVersion = "1.14.0"
	headlessName    = "botsteam-headless-chrome"
	headlessBin     = "out/Default/gen/src/bin/chrome-devtools-mcp.js"
	chromePath      = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	headlessHint    = "For browser interaction use the botsteam-headless-chrome MCP tools in this session. Do not use the native /browser subagent, attach to the user's Chrome, or substitute shell, HTTP fetch or static search for requested browser observations. Use a real page ID and element UID from tool results for clicks. If the MCP tools are missing or denied, report that blocker; do not bypass it. The profile is temporary and does not retain sign-ins across runs."
	// The user watches this page live in BotsTeam's Browser panel; it is the same
	// chat-scoped page a Pi Bot drives, with BotsTeam's grants and approvals.
	panelBrowserHint = "For browser interaction use the botsteam-browser MCP tools (Browser, BrowserPreview) in this session: they drive this chat's page, which the user sees live in BotsTeam's Browser panel. Do not use the native /browser subagent, attach to the user's Chrome, or substitute shell, HTTP fetch or static search for requested browser observations. Use snapshot uid and snapshot_id from the latest snapshot for click/fill; prefer evaluate to extract specific data over repeated full snapshots. Browser grants are the user's: if a call is denied or the panel host is offline, report that blocker; do not bypass or retry it unchanged."
)

// MCP stdio transport from the ACP session/new and session/resume schemas.
// Neither the client nor the model supplies commands, args or environment here.
type mcpEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type stdioMCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []mcpEnv `json:"env"`
}

func (m *Manager) headlessDir() string {
	return filepath.Join(m.root().dir, "chrome-devtools-mcp-"+headlessVersion)
}

func headlessEntry(root string) (string, error) {
	pkg := filepath.Join(root, "node_modules", "chrome-devtools-mcp")
	var info struct{ Name, Version string }
	raw, err := os.ReadFile(filepath.Join(pkg, "package.json"))
	entry := filepath.Join(pkg, filepath.FromSlash(headlessBin))
	st, statErr := os.Lstat(entry)
	if err != nil || json.Unmarshal(raw, &info) != nil || info.Name != "chrome-devtools-mcp" || info.Version != headlessVersion || statErr != nil || !st.Mode().IsRegular() {
		return "", errors.New("official headless browser package is missing or incomplete")
	}
	return entry, nil
}

// headlessPrerequisites is also used by the opt-in macOS Seatbelt probe.
func headlessPrerequisites() (string, error) {
	p, err := NewManager(os.TempDir()).headlessRuntime()
	return p.node, err
}

func (m *Manager) prepareHeadless(ctx context.Context, cwd string) (p headlessRuntime, err error) {
	if _, _, err = m.Executable(); err != nil {
		return
	}
	if p, err = m.headlessRuntimeFor(cwd); err != nil {
		return
	}
	if p.entry != "" {
		return
	}
	r := m.root()
	r.headlessMu.Lock()
	defer r.headlessMu.Unlock()
	if p.entry, err = headlessEntry(m.headlessDir()); err == nil {
		return
	}
	install, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err = m.installHeadlessBrowser(install, p); err == nil {
		p.entry, err = headlessEntry(m.headlessDir())
	} else if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("preparing the official ACP headless browser timed out; check npm registry connectivity")
	}
	return
}

// In ACP only, /browser is a shortcut for this session's MCP tools, not for
// AGY's built-in browser subagent. Preserve other input verbatim.
func acpBrowserRequest(message string) string {
	return browserShortcut(message, "Use the isolated headless browser for this request:")
}

// acpPanelBrowserRequest is the /browser shortcut when the Run has the Browser panel endpoint.
func acpPanelBrowserRequest(message string) string {
	return browserShortcut(message, "Use this chat's Browser (botsteam-browser MCP tools, shown in the Browser panel) for this request:")
}

func browserShortcut(message, lead string) string {
	rest, ok := strings.CutPrefix(strings.TrimLeftFunc(message, unicode.IsSpace), "/browser")
	if !ok {
		return message
	}
	if r, _ := utf8.DecodeRuneInString(rest); rest != "" && !unicode.IsSpace(r) {
		return message
	}
	return strings.TrimSpace(lead + "\n" + strings.TrimSpace(rest))
}

// headlessMCP is used by the macOS Seatbelt fixture. Production uses the
// detected executable and only drops Chrome's nested sandbox under Seatbelt.
func headlessMCP(node, entry, tmp string) stdioMCPServer {
	return headlessRuntime{browser: chromePath, node: node, entry: entry, seatbelt: true}.server(tmp)
}

func (p headlessRuntime) server(tmp string) stdioMCPServer {
	args := []string{p.entry, "--headless", "--isolated", "--executablePath=" + p.browser, "--no-file-navigations", "--no-performance-crux", "--no-category-performance", "--no-category-emulation", "--no-category-memory", "--no-category-network"}
	if p.seatbelt && runtime.GOOS == "darwin" {
		args = append(args, "--chrome-arg=--no-sandbox")
	}
	return stdioMCPServer{Name: headlessName, Command: p.node, Args: args, Env: []mcpEnv{{"TMPDIR", tmp}, {"TMP", tmp}, {"TEMP", tmp}, {"NODE_OPTIONS", ""}, {"NODE_PATH", ""}, {"CHROME_DEVTOOLS_MCP_NO_USAGE_STATISTICS", "1"}, {"CHROME_DEVTOOLS_MCP_NO_UPDATE_CHECKS", "1"}, {"CHROME_DEVTOOLS_MCP_NO_CONFIG_DISCOVERY", "1"}}}
}

func unavailableBrowserHint(err error) string {
	reason := "not available to this workspace or role"
	if err != nil {
		reason = bound(err.Error(), 256)
	}
	return "\n\nThe isolated ACP browser is unavailable for this run: " + reason + ". For browser requests, report this blocker; do not use the native /browser subagent, attach to personal Chrome, or substitute shell for browser evidence. Other tasks can proceed."
}

// acpBrowserAllowed reports whether the Bot's configured tool capabilities
// allow attaching the local headless browser MCP. Nil/absent capabilities
// preserve legacy defaults; an explicit list without "browser" skips launching
// chrome-devtools-mcp and keeps non-browser Bots' tool schemas small.
func acpBrowserAllowed(env map[string]string) bool {
	raw, ok := env["BOTSTEAM_TOOL_CAPABILITIES"]
	if !ok || strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return true
	}
	var caps []string
	if err := json.Unmarshal([]byte(raw), &caps); err != nil {
		return true
	}
	return core.AllowsToolCapability(caps, "browser")
}

// BrowserMode advertises the ACP route if installed or preparable; it does not
// launch AGY or probe Chrome. Never fall back to personal Chrome.
func (m *Manager) BrowserMode() string {
	if _, _, err := m.Executable(); err == nil && m.suspension() == nil {
		if _, err := m.headlessRuntime(); err == nil {
			return "headless"
		}
	}
	return ""
}

func (m *Manager) installHeadlessBrowser(ctx context.Context, p headlessRuntime) error {
	r := m.root()
	stage, err := safefile.CreatePrivateDir(r.dir, ".headless-mcp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Do not inherit project or user .npmrc, and never run npm lifecycle scripts.
	// The exact official package is self-contained and has no runtime dependencies.
	command := p.npm
	var prefix []string
	if runtime.GOOS == "windows" {
		command = p.node
		prefix = append(prefix, p.npm)
	}
	args := append(prefix, "install", "--prefix="+stage, "--userconfig="+filepath.Join(stage, "user.npmrc"), "--globalconfig="+filepath.Join(stage, "global.npmrc"), "--registry=https://registry.npmjs.org", "--engine-strict", "--ignore-scripts", "--no-audit", "--no-fund", "--no-update-notifier", "--save-exact", "chrome-devtools-mcp@"+headlessVersion)
	cmd := exec.Command(command, args...)
	cmd.Dir = stage
	cmd.Stderr = &ringBuffer{} // npm diagnostics may contain local config; don't return verbatim
	cmd.Env = headlessEnv(m.environment(nil, stage))
	sup, err := process.Start(cmd)
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		_ = sup.Stop(context.Background())
		return ctx.Err()
	case <-sup.Done():
		if err = sup.Wait(); err != nil {
			return errors.New("could not install official Chrome DevTools MCP; check network access and the installed Node.js/npm version, then retry")
		}
	}
	if _, err = headlessEntry(stage); err != nil {
		return err
	}
	// Only reached under headlessMu when the entry is missing, so no Run uses it.
	if err = os.RemoveAll(m.headlessDir()); err != nil {
		return err
	}
	return os.Rename(stage, m.headlessDir())
}

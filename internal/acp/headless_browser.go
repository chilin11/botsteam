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

func headlessPrerequisites() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("Antigravity headless browser requires a Mac host")
	}
	if st, err := os.Stat(chromePath); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return "", errors.New("install Google Chrome in /Applications to use the headless browser")
	}
	node, err := exec.LookPath("node")
	if err != nil || !filepath.IsAbs(node) {
		return "", errors.New("install Node.js (20.19+, 22.12+ or newer LTS) and ensure it is on the BotsTeam host PATH")
	}
	return node, nil
}

func (m *Manager) headlessCheck() (node, entry string, err error) {
	node, err = headlessPrerequisites()
	if err != nil {
		return "", "", err
	}
	entry, err = headlessEntry(m.headlessDir())
	if err != nil {
		if npm, npmErr := exec.LookPath("npm"); npmErr != nil || !filepath.IsAbs(npm) {
			return "", "", errors.New("npm is required to prepare the official ACP headless browser")
		}
		return node, "", nil
	}
	return node, entry, nil
}

func (m *Manager) headlessAvailability() (string, error) {
	node, _, err := m.headlessCheck()
	return node, err
}

// Runs share account leases, so concurrent first Runs serialize the one-time
// install on the root and re-check after waiting.
func (m *Manager) prepareHeadless(ctx context.Context) (node, entry string, err error) {
	if _, _, err = m.Executable(); err != nil {
		return
	}
	if node, entry, err = m.headlessCheck(); err != nil || entry != "" {
		return
	}
	r := m.root()
	r.headlessMu.Lock()
	defer r.headlessMu.Unlock()
	if entry, err = headlessEntry(m.headlessDir()); err == nil {
		return // another Run finished the install while we waited
	}
	install, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err = m.installHeadlessBrowser(install); err == nil {
		entry, err = headlessEntry(m.headlessDir())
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

// The MCP server is AGY's stdio child, so Chrome inherits the account
// Seatbelt. macOS cannot apply Chrome's own renderer sandbox on top of it:
// pages never get a main frame ("Requesting main frame too early!"). Chrome's
// sandbox is therefore disabled for this research-only, temporary-profile
// browser; the outer account Seatbelt and --no-file-navigations remain.
func headlessMCP(node, entry, tmp string) stdioMCPServer {
	return stdioMCPServer{Name: headlessName, Command: node,
		Args: []string{
			entry, "--headless", "--isolated", "--executablePath=" + chromePath, "--chrome-arg=--no-sandbox",
			"--no-file-navigations", "--no-performance-crux",
			"--no-category-performance", "--no-category-emulation", "--no-category-memory", "--no-category-network",
		},
		Env: []mcpEnv{{"TMPDIR", tmp}, {"TMP", tmp}, {"TEMP", tmp}, {"NODE_OPTIONS", ""}, {"NODE_PATH", ""}, {"CHROME_DEVTOOLS_MCP_NO_USAGE_STATISTICS", "1"}, {"CHROME_DEVTOOLS_MCP_NO_UPDATE_CHECKS", "1"}, {"CHROME_DEVTOOLS_MCP_NO_CONFIG_DISCOVERY", "1"}},
	}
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
		if _, err := m.headlessAvailability(); err == nil {
			return "headless"
		}
	}
	return ""
}

func (m *Manager) installHeadlessBrowser(ctx context.Context) error {
	r := m.root()
	npm, err := exec.LookPath("npm")
	if err != nil || !filepath.IsAbs(npm) {
		return errors.New("npm is required for the first headless browser installation")
	}
	stage, err := os.MkdirTemp(r.dir, ".headless-mcp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Do not inherit project or user .npmrc, and never run npm lifecycle scripts.
	// The exact official package is self-contained and has no runtime dependencies.
	cmd := exec.Command(npm, "install", "--prefix="+stage, "--userconfig="+filepath.Join(stage, "user.npmrc"), "--globalconfig="+filepath.Join(stage, "global.npmrc"), "--registry=https://registry.npmjs.org", "--engine-strict", "--ignore-scripts", "--no-audit", "--no-fund", "--no-update-notifier", "--save-exact", "chrome-devtools-mcp@"+headlessVersion)
	cmd.Dir = stage
	cmd.Stderr = &ringBuffer{} // npm diagnostics may contain local config; don't return verbatim
	for _, line := range m.environment(nil, stage) {
		key, _, _ := strings.Cut(line, "=")
		switch key = strings.ToUpper(key); {
		case strings.HasPrefix(key, "NPM_CONFIG_"), key == "NODE_PATH", key == "NODE_OPTIONS":
		default:
			cmd.Env = append(cmd.Env, line)
		}
	}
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

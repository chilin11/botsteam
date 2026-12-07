package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/process"
)

type headlessRuntime struct {
	browser, node, npm, entry string
	seatbelt                  bool
}

const headlessBrowserPathEnv = "BOTSTEAM_ACP_BROWSER_PATH"

func regularHostExecutable(path, host string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && ((host == "windows" && strings.EqualFold(filepath.Ext(path), ".exe")) || (host != "windows" && st.Mode().Perm()&0111 != 0))
}

func browserExecutable(host string, getenv func(string) string) (string, error) {
	if override := getenv(headlessBrowserPathEnv); override != "" {
		if !regularHostExecutable(override, host) {
			return "", errors.New("BOTSTEAM_ACP_BROWSER_PATH must name an existing absolute browser executable")
		}
		return override, nil
	}
	if host == "darwin" {
		if regularHostExecutable(chromePath, host) {
			return chromePath, nil
		}
		return "", errors.New("install Google Chrome in /Applications or configure the host browser path")
	}
	if host == "windows" {
		for _, vendor := range [][]string{{"Google", "Chrome", "Application", "chrome.exe"}, {"Microsoft", "Edge", "Application", "msedge.exe"}} {
			for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
				if dir := getenv(key); filepath.IsAbs(dir) {
					p := filepath.Join(append([]string{dir}, vendor...)...)
					if regularHostExecutable(p, host) {
						return p, nil
					}
				}
			}
		}
		return "", errors.New("install Google Chrome or Microsoft Edge, or configure BOTSTEAM_ACP_BROWSER_PATH")
	}
	return "", errors.New("Antigravity headless browser is unavailable on this host")
}

func findNode(host string) string {
	name := "node"
	if host == "windows" {
		name = "node.exe"
	}
	if p, err := exec.LookPath(name); err == nil && regularHostExecutable(p, host) {
		return p
	}
	if host == "windows" {
		for _, k := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if p := filepath.Join(os.Getenv(k), "nodejs", name); regularHostExecutable(p, host) {
				return p
			}
		}
	}
	return ""
}

func supportedNodeVersion(raw string) bool {
	var major, minor, patch int
	n, _ := fmt.Sscanf(strings.TrimSpace(raw), "v%d.%d.%d", &major, &minor, &patch)
	return n == 3 && (major == 20 && minor >= 19 || major == 22 && minor >= 12 || major >= 23)
}

func (m *Manager) headlessRuntimeFor(cwd string) (p headlessRuntime, err error) {
	host := m.host()
	if host != "windows" && host != "darwin" {
		return p, errors.New("Antigravity headless browser is unavailable on this host")
	}
	p.browser, err = browserExecutable(host, os.Getenv)
	if err != nil {
		return p, err
	}
	p.node = findNode(host)
	if p.node == "" {
		return p, errors.New("install a supported Node.js release (20.19+, 22.12+ or newer LTS)")
	}
	p.entry, _ = headlessEntry(m.headlessDir())
	if p.entry == "" {
		if host == "windows" {
			p.npm = filepath.Join(filepath.Dir(p.node), "node_modules", "npm", "bin", "npm-cli.js")
			if st, e := os.Lstat(p.npm); e != nil || !st.Mode().IsRegular() {
				return p, errors.New("install npm with the selected Node.js distribution to prepare the browser")
			}
		} else {
			p.npm, _ = exec.LookPath("npm")
			if !regularHostExecutable(p.npm, host) {
				return p, errors.New("npm is required to prepare the official ACP headless browser")
			}
		}
	}
	if err := checkHeadlessDependencies(cwd, p.browser, p.node, p.npm); err != nil {
		return p, err
	}
	// Query only the trusted Node binary, from its install directory; do not
	// inherit preload settings or start a browser while computing readiness.
	if !m.headlessNodeVersion(p.node) {
		return p, errors.New("the browser needs Node.js 20.19+, 22.12+ or newer LTS")
	}
	return p, nil
}

var errProjectHeadlessDependency = errors.New("browser dependencies cannot run from the project folder")

func checkHeadlessDependencies(cwd string, dependencies ...string) error {
	if cwd == "" {
		return nil
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	for _, dep := range dependencies {
		if dep == "" {
			continue // npm is unnecessary when the managed package already exists
		}
		resolved, err := filepath.EvalSymlinks(dep)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(root, resolved); err == nil && filepath.IsLocal(rel) {
			return errProjectHeadlessDependency
		}
	}
	return nil
}

func (m *Manager) headlessNodeVersion(node string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.Command(node, "--version")
	cmd.Dir = filepath.Dir(node)
	cmd.Env = headlessEnv(m.environment(nil, os.TempDir()))
	out := &ringBuffer{}
	cmd.Stdout = out
	sup, err := process.Start(cmd)
	if err != nil {
		return false
	}
	select {
	case <-ctx.Done():
		sup.RequestStop()
		return false
	case <-sup.Done():
		return sup.Wait() == nil && supportedNodeVersion(out.String())
	}
}

func (m *Manager) headlessRuntime() (headlessRuntime, error) { return m.headlessRuntimeFor("") }

func headlessEnv(base []string) []string {
	env := make([]string, 0, len(base))
	for _, line := range base {
		key, _, _ := strings.Cut(line, "=")
		key = strings.ToUpper(key)
		if !strings.HasPrefix(key, "NPM_CONFIG_") && key != "NODE_PATH" && key != "NODE_OPTIONS" {
			env = append(env, line)
		}
	}
	return env
}

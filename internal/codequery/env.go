package codequery

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func within(base, p string) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		base, p = strings.ToLower(base), strings.ToLower(p)
	}
	r, e := filepath.Rel(base, p)
	return e == nil && filepath.IsLocal(r)
}
func externalDir(root, p string) string {
	if !filepath.IsAbs(p) || within(root, p) {
		return ""
	}
	real, e := filepath.EvalSymlinks(p)
	if e != nil || within(root, real) {
		return ""
	}
	st, e := os.Stat(real)
	if e != nil || !st.IsDir() {
		return ""
	}
	return real
}
func searchDirs(root string) []string {
	candidates := filepath.SplitList(os.Getenv("PATH"))
	home, _ := os.UserHomeDir()
	if filepath.IsAbs(home) {
		for _, suffix := range []string{"go/bin", ".local/bin", ".botsteam/code-tools/bin"} {
			candidates = append(candidates, filepath.Join(home, suffix))
		}
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin", "/usr/local/bin", "/usr/local/go/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	}
	var dirs []string
	for _, p := range candidates {
		d := externalDir(root, p)
		if d == "" || slices.Contains(dirs, d) {
			continue
		}
		st, e := os.Stat(d)
		if e != nil || runtime.GOOS != "windows" && st.Mode().Perm()&0002 != 0 || linksIntoProject(root, d) {
			continue
		}
		dirs = append(dirs, d)
	}
	return dirs
}

// A clean directory entry is not enough: a trusted bin directory can contain
// a link to a checkout's executable. Drop that directory from descendant PATH,
// too; rejecting only the top-level MCP server would leave LSP/CLI lookups open.
func linksIntoProject(root, dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return true
	}
	defer f.Close()
	for count := 0; count < 16384; {
		entries, err := f.ReadDir(256)
		if err != nil {
			return err != io.EOF
		}
		count += len(entries)
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			p := filepath.Join(dir, entry.Name())
			to, e := os.Readlink(p)
			if e != nil {
				return true
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(dir, to)
			}
			if within(root, to) {
				return true
			}
			if real, e := filepath.EvalSymlinks(p); e == nil && within(root, real) {
				return true
			}
		}
	}
	return true
}
func findExecutable(root string, dirs []string, name string) (string, error) {
	base := name
	if runtime.GOOS == "windows" {
		base += ".exe"
	}
	for _, d := range dirs {
		p := filepath.Join(d, base)
		real, e := filepath.EvalSymlinks(p)
		if e != nil || within(root, real) {
			continue
		}
		st, e := os.Stat(real)
		if e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode().Perm()&0111 != 0) {
			return real, nil
		}
	}
	return "", fmt.Errorf("%s not found: install it on the machine hosting this project in a trusted PATH directory or ~/.botsteam/code-tools/bin", name)
}
func childEnv(root string, dirs []string) []string {
	env := []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator)), "LANG=en_US.UTF-8", "GOENV=off", "GOTOOLCHAIN=local", "GOPACKAGESDRIVER=off", "GOWORK=off", "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0", "GOTELEMETRY=off", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "UV_OFFLINE=1", "UV_NO_CONFIG=1", "UV_NO_PROJECT=1", "UV_PYTHON_DOWNLOADS=never", "PIP_NO_INDEX=1", "NPM_CONFIG_OFFLINE=true", "NPM_CONFIG_IGNORE_SCRIPTS=true", "PYTHONSAFEPATH=1", "PYTHONNOUSERSITE=1", "NoDefaultCurrentDirectoryInExePath=1"}
	keys := []string{"HOME", "TMPDIR", "UV_CACHE_DIR", "UV_PYTHON_INSTALL_DIR"}
	if runtime.GOOS == "windows" {
		keys = append(keys, "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP")
	}
	for _, k := range keys {
		if d := externalDir(root, os.Getenv(k)); d != "" {
			env = append(env, k+"="+d)
		}
	}
	return env
}

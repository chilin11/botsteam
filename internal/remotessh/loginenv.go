package remotessh

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// A tool session's shell should behave like the user's own SSH login, as the
// desktop app does locally (desktop/shell-path.cjs): real HOME (git identity,
// ~/.ssh, Gradle/npm caches), login-shell PATH and toolchain locations. Temp
// files stay in the private session directory and provider credentials stay in
// the local App.
const (
	loginEnvStart = "__BOTSTEAM_ENV_START__"
	loginEnvEnd   = "__BOTSTEAM_ENV_END__"
	fallbackPath  = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// isolatedEnv is a minimal fixed environment rooted at a private directory.
func isolatedEnv(dir string, extra map[string]string) []string {
	env := map[string]string{"PATH": "/usr/bin:/bin", "HOME": dir, "USERPROFILE": dir, "TMPDIR": dir, "TMP": dir, "TEMP": dir, "PI_CODING_AGENT_DIR": dir, "NO_COLOR": "1", "TERM": "dumb", "LANG": "C.UTF-8"}
	if runtime.GOOS == "windows" {
		env["SystemRoot"] = os.Getenv("SystemRoot")
		env["WINDIR"] = os.Getenv("WINDIR")
		env["PATH"] = filepath.Join(env["SystemRoot"], "System32")
	}
	for k, v := range extra {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// limitBuffer keeps at most 64 KiB of subprocess output.
type limitBuffer struct {
	b        []byte
	overflow bool
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.b)+n > 64*1024 {
		b.overflow = true
		p = p[:max(0, 64*1024-len(b.b))]
	}
	b.b = append(b.b, p...)
	return n, nil
}

// Toolchain locations only (absolute paths); secrets are never imported.
var toolchainVars = []string{"JAVA_HOME", "ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_NDK_HOME", "GOPATH", "GOROOT", "NVM_DIR", "PNPM_HOME", "BUN_INSTALL", "VOLTA_HOME", "CARGO_HOME", "RUSTUP_HOME", "PYENV_ROOT", "GRADLE_USER_HOME"}

func loginEnvScript() string {
	return `printf '%s\n' '` + loginEnvStart + `'; for n in PATH ` + strings.Join(toolchainVars, " ") + `; do eval "v=\${$n-}"; [ -n "$v" ] && printf '%s=%s\n' "$n" "$v"; done; printf '%s\n' '` + loginEnvEnd + `'`
}

// parseLoginEnv reads NAME=value lines between the LAST markers; banners and
// rc-file noise are ignored. Only PATH and absolute toolchain paths survive.
func parseLoginEnv(output string) map[string]string {
	start, end := strings.LastIndex(output, loginEnvStart), strings.LastIndex(output, loginEnvEnd)
	out := map[string]string{}
	if start < 0 || end <= start {
		return out
	}
	allowed := map[string]bool{"PATH": true}
	for _, name := range toolchainVars {
		allowed[name] = true
	}
	for _, line := range strings.Split(output[start+len(loginEnvStart):end], "\n") {
		name, value, ok := strings.Cut(line, "=")
		if !ok || !allowed[name] || value == "" || len(value) > 32768 || strings.ContainsAny(value, "\r\x00") {
			continue
		}
		if name != "PATH" && !filepath.IsAbs(value) {
			continue
		}
		out[name] = value
	}
	return out
}

// mergePath keeps order, de-duplicates and drops relative entries (a "." in
// PATH would let a workspace binary shadow system tools).
func mergePath(parts ...string) string {
	seen, out := map[string]bool{}, []string{}
	for _, part := range parts {
		for _, dir := range strings.Split(part, ":") {
			if dir != "" && filepath.IsAbs(dir) && !seen[dir] {
				seen[dir] = true
				out = append(out, dir)
			}
		}
	}
	return strings.Join(out, ":")
}

var (
	loginEnvOnce  sync.Once
	loginEnvCache map[string]string
	probeLogin    = probeLoginEnv // replaceable in tests
)

func cachedLoginEnv() map[string]string {
	loginEnvOnce.Do(func() { loginEnvCache = probeLogin() })
	return loginEnvCache
}

// runEnv is the tool-session environment: the isolated base plus the SSH
// user's HOME, PATH and toolchain variables. TMPDIR remains the private
// session directory, which is removed when the session stops.
func runEnv(dir string, extra map[string]string) []string {
	base := map[string]string{}
	for _, kv := range isolatedEnv(dir, extra) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			base[k] = v
		}
	}
	login := cachedLoginEnv()
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		if st, e := os.Stat(home); e == nil && st.IsDir() {
			base["HOME"] = home
			delete(base, "USERPROFILE")
		}
	}
	for _, name := range []string{"USER", "LOGNAME", "SHELL"} {
		if v := os.Getenv(name); v != "" && !strings.ContainsAny(v, "\r\n\x00") && (name != "SHELL" || filepath.IsAbs(v)) {
			base[name] = v
		}
	}
	base["PATH"] = mergePath(login["PATH"], os.Getenv("PATH"), fallbackPath)
	for _, name := range toolchainVars {
		if v := login[name]; v != "" {
			base[name] = v
		} else if v := os.Getenv(name); filepath.IsAbs(v) {
			base[name] = v
		}
	}
	out := make([]string, 0, len(base))
	for k, v := range base {
		out = append(out, k+"="+v)
	}
	return out
}

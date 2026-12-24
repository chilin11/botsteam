package acp

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"botsteam/internal/safefile"
)

// Called after account isolation, only for local macOS chat runs. Keep HOME,
// XDG and sign-in settings intact; never link the host's entire tool profile.
func prepareMacTools(cmd *exec.Cmd, tmp, hostHome string) func() {
	// macOS Unix sockets have a 104-byte path limit. The short name points
	// into the same encrypted Run directory, not a second plaintext workspace.
	var release func()
	short := tmp
	if dir, err := os.MkdirTemp("/private/tmp", "bt-"); err == nil {
		link := filepath.Join(dir, "t")
		if os.Symlink(tmp, link) == nil {
			short = link
			cmd.Env = append(cmd.Env, "TMPDIR="+link, "TMP="+link, "TEMP="+link)
			release = func() { _ = os.Remove(link); _ = os.Remove(dir) }
		} else {
			_ = os.Remove(dir)
		}
	}
	if !filepath.IsAbs(hostHome) || hostHome == "/" {
		return release
	}
	// An explicit pointer back to the full host profile must not bypass selective mapping.
	profiles := map[string]string{"CARGO_HOME": ".cargo", "GRADLE_USER_HOME": ".gradle", "GIT_CONFIG_GLOBAL": ".gitconfig", "NPM_CONFIG_USERCONFIG": ".npmrc"}
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		key, value, _ := strings.Cut(entry, "=")
		profile := profiles[strings.ToUpper(key)]
		if profile == "" || !filepath.IsAbs(value) {
			return false
		}
		path := filepath.Join(hostHome, profile)
		if filepath.Clean(value) == path {
			return true
		}
		a, err := os.Stat(value)
		if err != nil {
			return false
		}
		b, err := os.Stat(path)
		return err == nil && os.SameFile(a, b)
	})
	env := make(map[string]string)
	for _, entry := range cmd.Env {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	exists := func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && st.IsDir()
	}
	use := func(key, path string) {
		if env[key] == "" && filepath.IsAbs(path) && exists(path) {
			cmd.Env = append(cmd.Env, key+"="+path)
		}
	}
	use("GOCACHE", filepath.Join(hostHome, "Library/Caches/go-build"))
	if env["GOPATH"] == "" {
		use("GOMODCACHE", filepath.Join(hostHome, "go/pkg/mod"))
	}
	use("RUSTUP_HOME", filepath.Join(hostHome, ".rustup"))
	use("ELECTRON_CACHE", filepath.Join(hostHome, "Library/Caches/electron"))
	use("PIP_CACHE_DIR", filepath.Join(hostHome, "Library/Caches/pip"))
	use("UV_CACHE_DIR", filepath.Join(hostHome, "Library/Caches/uv"))
	use("UV_PYTHON_INSTALL_DIR", filepath.Join(hostHome, ".local/share/uv/python"))
	use("PNPM_STORE_DIR", filepath.Join(hostHome, "Library/pnpm/store"))
	use("YARN_CACHE_FOLDER", filepath.Join(hostHome, "Library/Caches/Yarn"))
	use("HOMEBREW_CACHE", filepath.Join(hostHome, "Library/Caches/Homebrew"))
	use("PLAYWRIGHT_BROWSERS_PATH", filepath.Join(hostHome, "Library/Caches/ms-playwright"))
	name, email := gitIdentity(filepath.Join(hostHome, ".gitconfig"))
	for _, prefix := range []string{"GIT_AUTHOR_", "GIT_COMMITTER_"} {
		if name != "" && env[prefix+"NAME"] == "" {
			cmd.Env = append(cmd.Env, prefix+"NAME="+name)
		}
		if email != "" && env[prefix+"EMAIL"] == "" {
			cmd.Env = append(cmd.Env, prefix+"EMAIL="+email)
		}
	}
	sdk := env["ANDROID_HOME"]
	if sdk == "" {
		sdk = env["ANDROID_SDK_ROOT"]
	}
	if sdk == "" {
		sdk = filepath.Join(hostHome, "Library/Android/sdk")
	}
	use("ANDROID_HOME", sdk)
	use("ANDROID_SDK_ROOT", sdk)

	// Only dependency data is shared. Keep init scripts, properties, daemon
	// state and npm logs in the isolated profile or this Run's private scratch.
	cache := func(key, folder string, entries ...string) {
		if env[key] != "" {
			return
		}
		created, linked := false, false
		for _, entry := range entries {
			source := filepath.Join(hostHome, folder, entry)
			if !exists(source) {
				continue
			}
			if !created {
				if safefile.CreatePrivateNamedDir(filepath.Join(tmp, folder)) != nil {
					return
				}
				created = true
			}
			if os.Symlink(source, filepath.Join(tmp, folder, entry)) == nil {
				linked = true
			}
		}
		if linked {
			cmd.Env = append(cmd.Env, key+"="+filepath.Join(short, folder))
		}
	}
	cache("CARGO_HOME", ".cargo", "registry", "git", "bin")
	cache("GRADLE_USER_HOME", ".gradle", "caches", "wrapper")
	if env["NPM_CONFIG_CACHE"] == "" {
		cache("npm_config_cache", ".npm", "_cacache")
	}
	return release
}

// Accept only simple, single-line assignments. Never resolve Git includes or helpers.
var gitUserField = regexp.MustCompile(`(?i)^(name|email)\s*=\s*(?:"([^"\\]+)"|([^"\\#;]+?))\s*(?:[#;].*)?$`)

func gitIdentity(path string) (name, email string) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	user, continued := false, false
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		skip := continued
		continued = strings.HasSuffix(line, `\`)
		if skip || continued {
			user = false
			continue
		}
		if strings.HasPrefix(line, "[") {
			user = strings.EqualFold(line, "[user]")
			continue
		}
		if !user || len(line) > 1024 || !utf8.ValidString(line) || strings.ContainsAny(line, "\x00\r") {
			continue
		}
		m := gitUserField.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		value := strings.TrimSpace(m[2] + m[3])
		if strings.EqualFold(m[1], "name") {
			name = value
		} else {
			email = value
		}
	}
	return
}

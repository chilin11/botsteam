package acp

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacToolsInsideAccountSandbox(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host, external := filepath.Join(root, "host"), filepath.Join(root, "external disk")
	account := filepath.Join(root, "runtime", "accounts", "a-"+strings.Repeat("1", 32))
	mount := filepath.Join(account, ".mounted")
	home := filepath.Join(mount, "home")
	tmp := filepath.Join(home, "tmp", "run-"+strings.Repeat("a", 24))
	for _, p := range []string{tmp, external, filepath.Join(host, ".gemini")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"Library/Caches/go-build", "go/pkg/mod", "Library/Android/sdk", ".gradle/caches", ".gradle/wrapper", ".npm/_cacache", ".rustup", ".cargo/registry", ".cargo/git", ".cargo/bin", "Library/Caches/electron", "Library/Caches/pip", "Library/Caches/uv", ".local/share/uv/python", "Library/pnpm/store", "Library/Caches/Yarn", "Library/Caches/Homebrew", "Library/Caches/ms-playwright"} {
		p := filepath.Join(host, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(external, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{".gradle/gradle.properties", ".gradle/init.gradle", ".npmrc", ".gemini/marker", ".cargo/credentials", ".cargo/credentials.toml", ".cargo/config.toml"} {
		if err := os.WriteFile(filepath.Join(host, path), []byte("host only"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(host, ".gitconfig"), []byte(`[user]
 name = "Test User" # comment
 email = test@example.org
[credential]
 name = wrong
[includeIf "gitdir:*"]
 email = wrong
[url "other"]
 name = wrong
[include]
 email = wrong
`), 0600); err != nil {
		t.Fatal(err)
	}
	args, profile := accountSandboxArgs(&accountLease{dir: account, mount: mount}, home, []string{host})
	args = append(args, "-p", profile, "/bin/sh", "-ec", `
[ "$HOME" = "$1" ] && [ "$CFFIXED_USER_HOME" = "$1" ] || exit 1
[ "$TMPDIR" -ef "$2" ] && [ "$TEMP" = "$TMPDIR" ] && [ "$TMP" = "$TMPDIR" ] || exit 2
for path in "$GOCACHE" "$GOMODCACHE" "$ANDROID_HOME" "$ANDROID_SDK_ROOT" "$RUSTUP_HOME" "$GRADLE_USER_HOME/caches" "$GRADLE_USER_HOME/wrapper" "$npm_config_cache/_cacache" "$CARGO_HOME/registry" "$CARGO_HOME/git" "$CARGO_HOME/bin" "$ELECTRON_CACHE" "$PIP_CACHE_DIR" "$UV_CACHE_DIR" "$UV_PYTHON_INSTALL_DIR" "$PNPM_STORE_DIR" "$YARN_CACHE_FOLDER" "$HOMEBREW_CACHE" "$PLAYWRIGHT_BROWSERS_PATH"; do
  [ "$path" -ef "$3" ] || exit 3
done
[ ! -e "$GRADLE_USER_HOME/gradle.properties" ] && [ ! -e "$GRADLE_USER_HOME/init.gradle" ] && [ ! -e "$HOME/.npmrc" ] || exit 4
if /bin/cat "$4/.gemini/marker" 2>/dev/null; then exit 5; fi
if /usr/bin/security help >/dev/null 2>&1; then exit 6; fi
for path in "$CARGO_HOME/credentials" "$CARGO_HOME/credentials.toml" "$CARGO_HOME/config.toml" "$HOME/.gitconfig"; do
 [ ! -e "$path" ] && [ ! -L "$path" ] || exit 7
done
[ "$GIT_AUTHOR_NAME" = 'Test User' ] && [ "$GIT_COMMITTER_NAME" = 'Test User' ] && [ "$GIT_AUTHOR_EMAIL" = test@example.org ] && [ "$GIT_COMMITTER_EMAIL" = test@example.org ] || exit 8
printf %s "$TMPDIR"`, "mac-tools", home, tmp, external, host)
	cmd := exec.Command(accountSandbox, args[1:]...)
	cmd.Env = []string{"HOME=" + home, "CFFIXED_USER_HOME=" + home, "TMPDIR=" + tmp}
	release := prepareMacTools(cmd, tmp, host)
	if release == nil {
		t.Fatal("missing private short path")
	}
	t.Cleanup(release)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sandbox: %v %s", err, out)
	}
	alias := string(out)
	ln, err := net.Listen("unix", filepath.Join(alias, "build.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	release()
	if _, err := os.Lstat(filepath.Dir(alias)); !os.IsNotExist(err) {
		t.Fatal("short path leaked")
	}
	if err := os.RemoveAll(tmp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatal("Run cleanup touched host cache")
	}
}

func TestMacToolsPreserveExplicitPaths(t *testing.T) {
	host := t.TempDir()
	for _, p := range []string{"go/pkg/mod", "Library/Caches/go-build", ".gradle/caches", ".npm/_cacache", "Library/Android/sdk", ".cargo/bin", "Library/Caches/pip"} {
		if err := os.MkdirAll(filepath.Join(host, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/usr/bin/true")
	cmd.Env = []string{"GOPATH=/custom", "GOCACHE=off", "ANDROID_HOME=/own", "NPM_CONFIG_CACHE=/custom", "GRADLE_USER_HOME=/custom", "CARGO_HOME=/custom", "PIP_CACHE_DIR=/custom"}
	if release := prepareMacTools(cmd, t.TempDir(), host); release != nil {
		defer release()
	}
	for _, kv := range cmd.Env {
		if strings.Contains(kv, host) || strings.HasPrefix(kv, "npm_config_cache=") || strings.Contains(kv, "t/.gradle") || strings.Contains(kv, "t/.cargo") {
			t.Errorf("overrode explicit setting: %s", kv)
		}
	}
}

func TestMacToolsDoNotInheritFullProfiles(t *testing.T) {
	host := t.TempDir()
	cargo := filepath.Join(host, ".cargo")
	if err := os.MkdirAll(filepath.Join(cargo, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(host, "cargo-link")
	if err := os.Symlink(cargo, alias); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(host, ".gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n name = Host\n email = host@example.org\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/true")
	cmd.Env = []string{"CARGO_HOME=" + alias, "GIT_CONFIG_GLOBAL=" + config, "GRADLE_USER_HOME=" + filepath.Join(host, ".gradle"), "npm_config_userconfig=" + filepath.Join(host, ".npmrc"), "GIT_AUTHOR_NAME=Custom", "GIT_COMMITTER_EMAIL=custom@example.org"}
	tmp := t.TempDir()
	if release := prepareMacTools(cmd, tmp, host); release != nil {
		defer release()
	}
	for _, entry := range cmd.Env {
		if strings.Contains(entry, host) || entry == "GIT_AUTHOR_NAME=Host" || entry == "GIT_COMMITTER_EMAIL=host@example.org" || strings.HasPrefix(entry, "PIP_CACHE_DIR=") {
			t.Fatalf("unexpected inherited setting: %s", entry)
		}
	}
	if _, err := os.Readlink(filepath.Join(tmp, ".cargo", "bin")); err != nil {
		t.Fatal(err)
	}
}

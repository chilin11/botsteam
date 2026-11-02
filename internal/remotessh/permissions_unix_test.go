//go:build linux || darwin

package remotessh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func permissionWorkspace(t *testing.T) (*FileWorkspace, string) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w, root
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(st.Sys().(*syscall.Stat_t).Ino)
}

// New files follow the umask like ordinary tools (local app: 0644), not 0600;
// existing files keep their mode.
func TestRemoteWriteModesFollowUmaskAndPreserveExisting(t *testing.T) {
	w, root := permissionWorkspace(t)
	ctx := context.Background()
	mask := unix.Umask(0)
	unix.Umask(mask)
	want := os.FileMode(0o644)
	if runtime.GOOS == "linux" {
		want = os.FileMode((0o666 &^ uint32(mask)) | 0o600)
	}
	if _, err := w.Apply(ctx, "web/index.html", "missing", "<p>hi</p>\n"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(root, "web", "index.html")); st.Mode().Perm() != want {
		t.Fatalf("new file mode = %v, want %v", st.Mode().Perm(), want)
	}
	script := filepath.Join(root, "run.sh")
	os.WriteFile(script, []byte("#!/bin/sh\n"), 0o750)
	os.Chmod(script, 0o750)
	snap, _ := w.Read(ctx, "run.sh")
	if _, err := w.Apply(ctx, "run.sh", snap.Version, "#!/bin/sh\necho ok\n"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(script); st.Mode().Perm() != 0o750 {
		t.Fatalf("existing mode lost: %v", st.Mode().Perm())
	}
}

// A writable file owned by another user is edited in place (owner, group and
// inode kept) instead of being replaced by a file owned by the SSH user.
func TestRemoteWriteKeepsForeignOwnershipByEditingInPlace(t *testing.T) {
	w, root := permissionWorkspace(t)
	ctx := context.Background()
	path := filepath.Join(root, "shared.conf")
	os.WriteFile(path, []byte("a=1\n"), 0o664)
	own := inode(t, path)
	snap, _ := w.Read(ctx, "shared.conf")
	if _, err := w.Apply(ctx, "shared.conf", snap.Version, "a=2\n"); err != nil {
		t.Fatal(err)
	}
	if inode(t, path) == own {
		t.Fatal("own file should be replaced atomically")
	}
	defer func(previous func() int) { currentUID = previous }(currentUID)
	currentUID = func() int { return -12345 } // the file now looks foreign
	foreign := inode(t, path)
	snap, _ = w.Read(ctx, "shared.conf")
	if _, err := w.Apply(ctx, "shared.conf", snap.Version, "a=3\n"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "a=3\n" || inode(t, path) != foreign {
		t.Fatalf("foreign file not edited in place: %q", b)
	}
	if _, err := w.Apply(ctx, "shared.conf", snap.Version, "stale\n"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale in-place write err = %v", err)
	}
}

// OS refusals are reported as the SSH user's permission, never as an escape.
func TestRemotePermissionDeniedIsNotReportedAsEscape(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permission bits")
	}
	w, root := permissionWorkspace(t)
	ctx := context.Background()
	locked := filepath.Join(root, "locked")
	os.Mkdir(locked, 0o500)
	os.WriteFile(filepath.Join(root, "secret.txt"), []byte("x"), 0o000)
	sealed := filepath.Join(root, "sealed")
	os.Mkdir(sealed, 0o000)
	t.Cleanup(func() { os.Chmod(locked, 0o700); os.Chmod(sealed, 0o700) })
	cases := map[string]error{}
	_, cases["new file in read-only folder"] = w.Apply(ctx, "locked/a.txt", "missing", "x")
	_, cases["new folder in read-only folder"] = w.Apply(ctx, "locked/sub/a.txt", "missing", "x")
	_, cases["unreadable file"] = w.Read(ctx, "secret.txt")
	_, cases["unlistable folder"] = w.List(ctx, "sealed")
	_, cases["through unsearchable folder"] = w.Read(ctx, "sealed/a.txt")
	for name, err := range cases {
		if !errors.Is(err, ErrPermission) || errors.Is(err, ErrEscape) {
			t.Fatalf("%s: err = %v, want ErrPermission", name, err)
		}
	}
	if _, err := makeDirectory(locked, "x", ""); !errors.Is(err, ErrPermission) {
		t.Fatalf("picker mkdir err = %v", err)
	}
	// The error survives the helper wire format.
	if err := remoteError(cases["unreadable file"].Error()); !errors.Is(err, ErrPermission) {
		t.Fatalf("wire error lost its kind: %v", err)
	}
}

func TestLoginEnvParsingAndPathMerge(t *testing.T) {
	out := parseLoginEnv("Welcome!\n" + loginEnvStart + "\nPATH=/home/me/.nvm/bin:.:/usr/bin\nJAVA_HOME=/opt/jdk\nANDROID_HOME=relative/sdk\nAWS_SECRET_ACCESS_KEY=leak\n" + loginEnvEnd + "\nbye")
	if out["PATH"] != "/home/me/.nvm/bin:.:/usr/bin" || out["JAVA_HOME"] != "/opt/jdk" || out["ANDROID_HOME"] != "" || out["AWS_SECRET_ACCESS_KEY"] != "" {
		t.Fatalf("parsed = %v", out)
	}
	if got := mergePath(out["PATH"], "/usr/bin:/bin", fallbackPath); !strings.HasPrefix(got, "/home/me/.nvm/bin:/usr/bin:/bin:/usr/local/sbin") || strings.Contains(got, ":.:") {
		t.Fatalf("merged PATH = %s", got)
	}
	if len(parseLoginEnv("no markers")) != 0 {
		t.Fatal("unmarked output parsed")
	}
}

func TestRunEnvUsesUserHomeAndToolchainsButKeepsPiPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("USER", "dev")
	defer func(previous func() map[string]string) { probeLogin = previous; loginEnvOnce = sync.Once{} }(probeLogin)
	loginEnvOnce = sync.Once{}
	probeLogin = func() map[string]string {
		return map[string]string{"PATH": "/opt/android/platform-tools:/usr/local/go/bin", "JAVA_HOME": "/usr/lib/jvm/java-17", "ANDROID_HOME": "/opt/android"}
	}
	private := t.TempDir()
	env := map[string]string{}
	for _, kv := range runEnv(private, map[string]string{"OPENAI_API_KEY": "provider-secret"}) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if env["HOME"] != home || env["USER"] != "dev" || env["JAVA_HOME"] != "/usr/lib/jvm/java-17" || env["ANDROID_HOME"] != "/opt/android" {
		t.Fatalf("user environment missing: %v", env)
	}
	if !strings.HasPrefix(env["PATH"], "/opt/android/platform-tools:/usr/local/go/bin:/usr/bin:/bin") || !strings.Contains(env["PATH"], "/usr/local/bin") {
		t.Fatalf("PATH = %s", env["PATH"])
	}
	if env["PI_CODING_AGENT_DIR"] != private || env["TMPDIR"] != private || env["OPENAI_API_KEY"] != "provider-secret" {
		t.Fatalf("private Run settings lost: %v", env)
	}
}

// The real probe runs the user's login shell and reads ~/.profile.
func TestProbeLoginEnvReadsTheLoginShellProfile(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, ".profile"), []byte("echo banner\nJAVA_HOME=/opt/jdk17; export JAVA_HOME\nPATH=/opt/tools/bin:$PATH; export PATH\n"), 0o600)
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	got := probeLoginEnv()
	if got["JAVA_HOME"] != "/opt/jdk17" || !strings.HasPrefix(got["PATH"], "/opt/tools/bin:") {
		t.Fatalf("probe = %v", got)
	}
}

// Debian's default bash setup: ~/.profile sources ~/.bashrc, which returns
// early unless interactive. Toolchains added after that guard (nvm, SDKs) must
// still be found, as in a real SSH login.
func TestProbeLoginEnvReadsInteractiveBashrc(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("bash not installed")
	}
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, ".profile"), []byte("if [ -n \"$BASH_VERSION\" ] && [ -f \"$HOME/.bashrc\" ]; then . \"$HOME/.bashrc\"; fi\n"), 0o600)
	os.WriteFile(filepath.Join(home, ".bashrc"), []byte("case $- in *i*) ;; *) return;; esac\nexport NVM_DIR=\"$HOME/.nvm\"\nPATH=\"$HOME/.nvm/versions/node/v24/bin:$PATH\"\nexport ANDROID_HOME=/opt/android-sdk\n"), 0o600)
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/bash")
	got := probeLoginEnv()
	if got["NVM_DIR"] != home+"/.nvm" || got["ANDROID_HOME"] != "/opt/android-sdk" || !strings.HasPrefix(got["PATH"], home+"/.nvm/versions/node/v24/bin:") {
		t.Fatalf("probe = %v", got)
	}
}

// A repository owned by another account (e.g. a shared /srv checkout) still
// gives a HEAD baseline. Needs a prepared repo; run in a container as another uid.
func TestGitHeadWorksForRepositoryOwnedByAnotherUser(t *testing.T) {
	root := os.Getenv("BOTSTEAM_FOREIGN_REPO")
	if root == "" {
		t.Skip("set BOTSTEAM_FOREIGN_REPO to a repository owned by another uid")
	}
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	base, err := w.GitHead(context.Background(), "README.md", private)
	if err != nil || base.Content != "shared\n" {
		t.Fatalf("baseline = %+v, %v", base, err)
	}
}

// Real ownership: shared.conf belongs to another uid but is group-writable.
// After an edit it must still belong to that uid/gid. Run in a container.
func TestSharedFileOwnedByAnotherUserKeepsOwner(t *testing.T) {
	root := os.Getenv("BOTSTEAM_SHARED_DIR")
	if root == "" {
		t.Skip("set BOTSTEAM_SHARED_DIR to a folder with a group-writable shared.conf owned by another uid")
	}
	path := filepath.Join(root, "shared.conf")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	snap, err := w.Read(context.Background(), "shared.conf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(context.Background(), "shared.conf", snap.Version, "edited\n"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	b, _ := os.ReadFile(path)
	was, now := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if string(b) != "edited\n" || was.Uid != now.Uid || was.Gid != now.Gid || before.Mode() != after.Mode() || was.Ino != now.Ino {
		t.Fatalf("owner/group/mode/inode changed: %d:%d %v -> %d:%d %v", was.Uid, was.Gid, before.Mode(), now.Uid, now.Gid, after.Mode())
	}
}

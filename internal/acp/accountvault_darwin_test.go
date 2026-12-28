package acp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type vaultTestStatus int

func (s vaultTestStatus) ExitCode() int { return int(s) }
func (s vaultTestStatus) Error() string { return "synthetic tool failure" }

func TestAccountVaultKeychainProtocol(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		fresh                  bool
		status                 vaultTestStatus
		mismatch, add, success bool
	}{
		{"new", true, 44, false, true, true}, {"locked", true, 36, false, false, false}, {"lost key", false, 44, false, false, false}, {"failed readback", true, 44, true, true, false}, {"reuse", false, 0, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const kc = "/Users/test user/Library/Keychains/login.keychain-db"
			existing := strings.Repeat("b", 64)
			var added string
			mock := func(in []byte, tool string, args ...string) ([]byte, error) {
				if tool != "/usr/bin/security" {
					t.Fatal(tool)
				}
				switch args[0] {
				case "login-keychain":
					return []byte(`    "` + kc + `"` + "\n"), nil
				case "find-generic-password":
					if len(in) != 0 || len(args) != 7 || args[1] != "-s" || args[2] != vaultService || args[3] != "-a" || args[5] != "-w" || args[6] != kc {
						t.Fatal("wrong Keychain item selection")
					}
					if added == "" && tc.status != 0 {
						return nil, tc.status
					}
					if added != "" && !tc.mismatch {
						return []byte(added + "\n"), nil
					}
					return []byte(existing + "\n"), nil
				case "-q":
					if len(args) != 2 || args[1] != "-i" {
						t.Fatal("secret on argv")
					}
					m := regexp.MustCompile(`^add-generic-password -s ` + regexp.QuoteMeta(vaultService) + ` -a [a-f0-9]{64} -w ([a-f0-9]{64}) "` + regexp.QuoteMeta(kc) + `"\n$`).FindSubmatch(in)
					if len(m) != 2 {
						t.Fatal("unexpected Keychain stdin")
					}
					added = string(m[1])
					return nil, nil
				default:
					t.Fatal("unexpected helper")
					return nil, nil
				}
			}
			key, err := vaultPassphrase("/synthetic/account", tc.fresh, mock)
			defer clear(key)
			if (added != "") != tc.add || (err == nil) != tc.success || (len(key) == 64) != tc.success {
				t.Fatal("unexpected Keychain result")
			}
		})
	}
}

func TestAccountSandboxAllowsAncestorMetadataForSQLite(t *testing.T) {
	l := &accountLease{
		dir:   "/tmp/runtime/accounts/a-0123456789abcdef0123456789abcdef",
		mount: "/tmp/runtime/accounts/a-0123456789abcdef0123456789abcdef/.mounted-123",
		home:  "/tmp/runtime/accounts/a-0123456789abcdef0123456789abcdef/.mounted-123/home",
	}
	args, profile := accountSandboxArgs(l, l.home, []string{"/Users/example"})
	joined := strings.Join(args, "\x00")
	for _, want := range []string{
		"-D\x00ACCOUNTS=/tmp/runtime/accounts",
		"-D\x00OWN_DIR=" + l.dir,
		"-D\x00OWN_MOUNT=" + l.mount,
		"-D\x00OWN_HOME=" + l.home,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing sandbox param %q in %v", want, args)
		}
	}
	denyAt := strings.Index(profile, "(deny file-read* file-write*")
	allowAt := strings.Index(profile, "(allow file-read-metadata")
	if denyAt < 0 || allowAt < 0 || allowAt < denyAt {
		t.Fatalf("ancestor metadata rule must follow accounts deny:\n%s", profile)
	}
	wantAllow := "(allow file-read-metadata\n  (literal (param \"ACCOUNTS\"))\n  (literal (param \"OWN_DIR\"))\n  (literal (param \"OWN_MOUNT\")))"
	if !strings.Contains(profile, wantAllow) {
		t.Fatalf("unexpected ancestor metadata rule:\n%s", profile)
	}
	if strings.Contains(profile, "(allow file-read-data") || strings.Contains(profile, "(subpath (param \"OWN_DIR\"))") || strings.Contains(profile, "(subpath (param \"OWN_MOUNT\"))") {
		t.Fatalf("sandbox overly broad:\n%s", profile)
	}
}

func TestAccountVaultRejectsUntrustedHome(t *testing.T) {
	if isolateAccountCommand(exec.Command("/bin/echo"), t.TempDir()) == nil {
		t.Fatal("accepted plaintext HOME")
	}
	d := t.TempDir()
	alias := filepath.Join(d, "link")
	if err := os.Symlink(d, alias); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openVaultWithKey(alias, func(string, bool) ([]byte, error) { t.Fatal("attempted key access"); return nil, nil }); err == nil {
		t.Fatal("accepted symlink account")
	}
}

// A crash can leave the fixed mountpoint behind: reuse it only while it is an
// empty, owner-only directory that nothing is mounted on.
func TestPrepareVaultMountReusesOnlyEmptyPrivateDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(dir, vaultMountName)
	for i := 0; i < 2; i++ { // fresh, then a leftover from a previous lease
		if err := prepareVaultMount(mount); err != nil {
			t.Fatal(i, err)
		}
		if fi, err := os.Lstat(mount); err != nil || fi.Mode().Perm() != 0o500 {
			t.Fatal("mountpoint not read-only", fi, err)
		}
	}
	if err := os.Chmod(mount, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mount, "planted"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if prepareVaultMount(mount) == nil {
		t.Fatal("accepted a non-empty mountpoint")
	}
	if err := os.Remove(filepath.Join(mount, "planted")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mount, 0o770); err != nil {
		t.Fatal(err)
	}
	if prepareVaultMount(mount) == nil {
		t.Fatal("accepted a group-accessible mountpoint")
	}
	if err := os.Remove(mount); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, mount); err != nil {
		t.Fatal(err)
	}
	if prepareVaultMount(mount) == nil {
		t.Fatal("accepted a symlinked mountpoint")
	}
}

func TestAccountVaultCrossProcessLock(t *testing.T) {
	const childDir = "BOTSTEAM_TEST_LOCKED_VAULT"
	if d := os.Getenv(childDir); d != "" {
		_, _, err := openVaultWithKey(d, func(string, bool) ([]byte, error) { t.Fatal("lock admitted another process"); return nil, nil })
		if err == nil || !strings.Contains(err.Error(), "busy") {
			t.Fatalf("expected lock refusal, got %v", err)
		}
		return
	}
	d := filepath.Join(t.TempDir(), "account")
	_, _, err := openVaultWithKey(d, func(string, bool) ([]byte, error) {
		c := exec.Command(os.Args[0], "-test.run=^TestAccountVaultCrossProcessLock$")
		c.Env = append(os.Environ(), childDir+"="+d)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("child: %v: %s", err, out)
		}
		return nil, errors.New("stop before image creation")
	})
	if err == nil || err.Error() != "stop before image creation" {
		t.Fatalf("unexpected parent result: %v", err)
	}
}

// Opt-in on a macOS desktop with DiskImages and Seatbelt. Never access the
// login Keychain; the only key is synthetic and every image lives in TempDir.
func TestAccountVaultDiskAndSandbox(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_ACCOUNT_VAULT") != "1" {
		t.Skip("set BOTSTEAM_TEST_ACCOUNT_VAULT=1 for scratch-only DiskImages + Seatbelt integration")
	}
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ambient := filepath.Join(r, "host")
	t.Setenv("HOME", ambient)
	t.Setenv("GRADLE_OPTS", "-Xmx512m -Dorg.gradle.daemon=true")
	accounts := filepath.Join(r, "runtime", "accounts")
	a := filepath.Join(accounts, "A")
	b := filepath.Join(accounts, "B")
	key := func(string, bool) ([]byte, error) {
		return []byte("synthetic-account-vault-test-not-a-credential"), nil
	}
	home, release, err := openVaultWithKey(a, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	other, closeB, err := openVaultWithKey(b, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeB(); err != nil {
			t.Error(err)
		}
	})
	if _, _, err := openVaultWithKey(a, key); err == nil {
		t.Fatal("second open succeeded")
	}
	forbidden := []string{filepath.Join(other, "fixture"), filepath.Join(ambient, ".gemini", "fixture"), filepath.Join(ambient, "Library", "Keychains", "fixture"), filepath.Join(r, "runtime", "profile", "fixture")}
	for _, p := range forbidden {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	forbidden = append(forbidden, filepath.Join(a, vaultImageName), filepath.Join(b, vaultImageName))
	script := `set -eu
[ "$PWD" = "$1" ] && [ "$HOME" = "$2" ] || exit 40
[ "$GRADLE_OPTS" = '-Xmx512m -Dorg.gradle.daemon=true -Dorg.gradle.daemon=false' ] || exit 47
accounts="$3"
own_dir="$4"
shift 4
read -r message
printf '%s' "$message" > "$HOME/marker"
if [ "$(/usr/bin/sqlite3 "$HOME/test.db" 'CREATE TABLE t(x); INSERT INTO t VALUES (42); SELECT x FROM t;')" != "42" ]; then echo "sqlite failed"; exit 44; fi
if /bin/ls "$accounts" >/dev/null 2>&1; then echo "unexpected readdir: $accounts"; exit 45; fi
if /bin/ls "$own_dir" >/dev/null 2>&1; then echo "unexpected readdir: $own_dir"; exit 46; fi
for p; do
  if /bin/cat "$p" >/dev/null 2>&1; then echo "unexpected read: $p"; exit 41; fi
  if ( : >> "$p" ) 2>/dev/null; then echo "unexpected write: $p"; exit 42; fi
done
if /usr/bin/security help >/dev/null 2>&1; then exit 43; fi
printf '%s' "$message"`
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, "isolated-fixture", r, home, accounts, a}, forbidden...)...)
	cmd.Dir = r
	cmd.Stdin = strings.NewReader("roundtrip\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := isolateAccountCommand(cmd, home); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("sandbox: %v: %s %s", err, stdout.String(), stderr.String())
	}
	if stdout.String() != "roundtrip" {
		t.Fatal("stdio not preserved")
	}
	// T3-style storage hints follow the real --gemini-dir and never leave the vault.
	profileCmd := exec.Command("/bin/true", "acp", "--gemini-dir", filepath.Join(home, "profile"))
	profileCmd.Env = []string{"SSH_CONNECTION=10.0.0.1 1 10.0.0.2 22", "GEMINI_HOME=/elsewhere"}
	if err := isolateAccountCommand(profileCmd, home); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, kv := range profileCmd.Env {
		got[kv]++
	}
	if got["GEMINI_HOME="+filepath.Join(home, "profile")] != 1 || got["SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0"] != 1 || got["AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"] != 1 || got["GEMINI_HOME=/elsewhere"] != 0 || got["SSH_CONNECTION=10.0.0.1 1 10.0.0.2 22"] != 0 {
		t.Fatalf("storage hints not applied: %v", profileCmd.Env)
	}
	if isolateAccountCommand(exec.Command("/bin/true", "acp", "--gemini-dir", filepath.Join(other, "profile")), home) == nil {
		t.Fatal("accepted profile outside the leased vault")
	}
	t.Run("quota", func(t *testing.T) { checkQuotaSandboxDarwin(t, home, r) })
	t.Run("native quota", func(t *testing.T) { checkNativeQuotaSandboxDarwin(t, home, r, other) })
	// A replaced HOME under the right mount is not the leased directory.
	if err := os.Rename(home, home+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if isolateAccountCommand(exec.Command("/bin/true"), home) == nil {
		t.Fatal("accepted replacement HOME")
	}
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(home+".old", home); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("HOME survived detach")
	}
	if isolateAccountCommand(exec.Command("/bin/true"), home) == nil {
		t.Fatal("accepted stale lease")
	}
	home2, release2, err := openVaultWithKey(a, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release2(); err != nil {
			t.Error(err)
		}
	}()
	// A stable HOME keeps agy's system prompt, and its prompt cache, intact
	// across Runs; the released lease object itself stays unusable.
	if home2 != home {
		t.Fatalf("account HOME moved between leases: %s -> %s", home, home2)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := isolateAccountCommand(exec.Command("/bin/true"), home2); err != nil {
		t.Fatal("old release dropped the current lease:", err)
	}
	if data, err := os.ReadFile(filepath.Join(home2, "marker")); err != nil || string(data) != "roundtrip" {
		t.Fatal("encrypted data did not persist")
	}
}

// A daemon started by a Run can outlive its process group with files open in
// the vault. Neither that nor a crash may block the account.
func TestAccountVaultClosesDespiteLeftoverDaemon(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_ACCOUNT_VAULT") != "1" {
		t.Skip("requires scratch DiskImages")
	}
	key := func(string, bool) ([]byte, error) { return []byte("synthetic-vault-recovery-test"), nil }
	const childDir = "BOTSTEAM_TEST_CRASHED_VAULT"
	if d := os.Getenv(childDir); d != "" {
		if _, _, err := openVaultWithKey(d, key); err != nil {
			t.Fatal(err)
		}
		os.Exit(0) // crash: the volume stays attached
	}
	dir := filepath.Join(t.TempDir(), "account")
	hold := func(home, name string) {
		t.Helper()
		log, err := os.Create(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		daemon := exec.Command("/bin/sleep", "300")
		daemon.Stdout = log
		if err := daemon.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := daemon.Process.Signal(syscall.Signal(0)); err != nil {
				t.Error("closing the vault ended an unrelated process:", err)
			}
			_ = daemon.Process.Kill()
			_ = daemon.Wait()
		})
	}
	home, release, err := openVaultWithKey(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	hold(home, "first")
	if err := release(); err != nil {
		t.Fatal("a leftover daemon kept the vault open:", err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestAccountVaultClosesDespiteLeftoverDaemon$")
	child.Env = append(os.Environ(), childDir+"="+dir)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child: %v: %s", err, out)
	}
	hold(home, "second")
	called := false
	reopened, closeAgain, err := openVaultWithKey(dir, func(path string, fresh bool) ([]byte, error) {
		called = !fresh
		return key(path, fresh)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !called || reopened != home {
		t.Error("expected a newly authenticated lease at the original HOME")
	}
	for _, name := range []string{"first", "second"} {
		if _, err := os.Stat(filepath.Join(reopened, name)); err != nil {
			t.Error(err)
		}
	}
	// Ejected by the user meanwhile: already closed, not an error.
	if _, err := runVaultTool(nil, hdiutil, "detach", filepath.Dir(reopened)); err != nil {
		t.Fatal(err)
	}
	if err := closeAgain(); err != nil {
		t.Fatal(err)
	}
}

// An interrupted eject can unmount the volume yet leave its device attached.
func TestAccountVaultClosesUnmountedDevice(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_ACCOUNT_VAULT") != "1" {
		t.Skip("requires scratch DiskImages")
	}
	key := func(string, bool) ([]byte, error) { return []byte("synthetic-vault-recovery-test"), nil }
	unmount := func(home string) {
		t.Helper()
		if out, err := exec.Command("/sbin/umount", filepath.Dir(home)).CombinedOutput(); err != nil {
			t.Fatalf("umount: %v: %s", err, out)
		}
	}
	const childDir = "BOTSTEAM_TEST_UNMOUNTED_VAULT"
	if d := os.Getenv(childDir); d != "" {
		home, _, err := openVaultWithKey(d, key)
		if err != nil {
			t.Fatal(err)
		}
		unmount(home)
		os.Exit(0)
	}
	dir := filepath.Join(t.TempDir(), "account")
	home, release, err := openVaultWithKey(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	unmount(home)
	if err := release(); err != nil {
		t.Fatal("an unmounted vault stayed attached:", err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestAccountVaultClosesUnmountedDevice$")
	child.Env = append(os.Environ(), childDir+"="+dir)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child: %v: %s", err, out)
	}
	_, release, err = openVaultWithKey(dir, key)
	if err != nil {
		t.Fatal("a leftover device blocked the account after a restart:", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}

// Several projects share or switch accounts at once, and every Run leaves a
// daemon behind. No Run may lose its vault and no later Run may be blocked.
func TestAccountVaultParallelProjectsWithLeftoverDaemons(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_ACCOUNT_VAULT") != "1" {
		t.Skip("requires scratch DiskImages")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(root)
	var opens atomic.Int32
	m.pool.openVault = func(dir string) (string, func() error, error) {
		opens.Add(1)
		return openVaultWithKey(dir, func(string, bool) ([]byte, error) { return []byte("synthetic-vault-parallel-test"), nil })
	}
	var ids []string
	for _, name := range []string{"One", "Two"} {
		a, err := m.CreateAccount(name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	if err := m.SelectAccount(ids[0]); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var daemons []*exec.Cmd
	t.Cleanup(func() {
		for _, d := range daemons {
			if err := d.Process.Signal(syscall.Signal(0)); err != nil {
				t.Error("closing a vault ended a leftover daemon:", err)
			}
			_ = d.Process.Kill()
			_ = d.Wait()
		}
	})
	run := func(project, round int) error {
		h, release, err := m.leaseAccount(t.Context(), false)
		if err != nil {
			return err
		}
		defer release()
		tmp := filepath.Join(h.tempRoot(), fmt.Sprintf("run-%d-%d", project, round))
		if err := os.MkdirAll(tmp, 0o700); err != nil {
			return err
		}
		log, err := os.Create(filepath.Join(tmp, "daemon.log"))
		if err != nil {
			return err
		}
		defer log.Close()
		daemon := exec.Command("/bin/sleep", "600")
		daemon.Stdout = log
		if err := daemon.Start(); err != nil {
			return err
		}
		mu.Lock()
		daemons = append(daemons, daemon)
		mu.Unlock()
		for i := range 5 + project*3 {
			time.Sleep(50 * time.Millisecond)
			if _, err := fmt.Fprintln(log, i); err != nil {
				return fmt.Errorf("lost the vault mid-run: %w", err)
			}
			if err := isolateAccountCommand(exec.Command("/bin/true"), h.privateRoot()); err != nil {
				return fmt.Errorf("lost the lease mid-run: %w", err)
			}
		}
		h.retireTemp(tmp)
		return nil
	}
	var wg sync.WaitGroup
	for project := range 6 {
		wg.Go(func() {
			for round := range 4 {
				if err := run(project, round); err != nil {
					t.Errorf("project %d round %d: %v", project, round, err)
				}
				if err := m.SelectAccount(ids[(project+round)%2]); err != nil {
					t.Errorf("project %d switch: %v", project, err)
				}
				time.Sleep(time.Duration(project*100) * time.Millisecond)
			}
		})
	}
	wg.Wait()
	t.Logf("%d runs, %d vault opens", len(daemons), opens.Load())
	for _, id := range ids {
		if err := m.SelectAccount(id); err != nil {
			t.Fatal(err)
		}
		if err := run(9, 0); err != nil {
			t.Fatal("blocked after parallel runs:", err)
		}
		if d, err := (&accountLease{image: filepath.Join(root, "accounts", id, vaultImageName)}).disk(); err != nil || d != nil {
			t.Fatal("vault stayed attached", err)
		}
	}
}

func TestAccountVaultRemove(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_ACCOUNT_VAULT") != "1" {
		t.Skip("set BOTSTEAM_TEST_ACCOUNT_VAULT=1 for scratch-only DiskImages integration")
	}
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r, "accounts", "a-"+strings.Repeat("1", 32))
	key := func(string, bool) ([]byte, error) {
		return []byte("synthetic-account-vault-test-not-a-credential"), nil
	}
	_, release, err := openVaultWithKey(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if removeAccountVault(dir) == nil {
		t.Fatal("removed an attached vault")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := removeAccountVault(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("vault directory survived")
	}
	if err := removeAccountVault(dir); err != nil {
		t.Fatal("not idempotent:", err)
	}
}

package acp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func makeQuotaSandboxDirs(t *testing.T, home string) (usage, tmp string) {
	t.Helper()
	usage = filepath.Join(home, "tmp", "usage-fixture")
	tmp = filepath.Join(usage, "tmp")
	if err := os.MkdirAll(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	return usage, tmp
}

func TestIsolateUsageCommandRejectsInvalidDarwinScope(t *testing.T) {
	home := t.TempDir()
	usage, tmp := makeQuotaSandboxDirs(t, home)
	command := func() *exec.Cmd {
		cmd := exec.Command("/bin/true", "usage", "--json")
		cmd.Dir = usage
		return cmd
	}
	t.Run("wrong invocation", func(t *testing.T) {
		for _, args := range [][]string{{"acp", "--json"}, {"usage"}, {"usage", "--json", "--gemini-dir", home}} {
			cmd := command()
			cmd.Args = append(cmd.Args[:1], args...)
			if err := isolateUsageCommand(cmd, home, usage); !errors.Is(err, errQuotaIsolation) {
				t.Fatalf("wrong command args %v: %v", args, err)
			}
		}
		cmd := command()
		cmd.Dir = home
		if err := isolateUsageCommand(cmd, home, usage); !errors.Is(err, errQuotaIsolation) {
			t.Fatalf("wrong cwd: %v", err)
		}
	})
	t.Run("private paths required", func(t *testing.T) {
		outside := t.TempDir()
		cmd := command()
		cmd.Dir = outside
		if err := isolateUsageCommand(cmd, home, outside); !errors.Is(err, errQuotaIsolation) {
			t.Fatalf("HOME outside home/tmp: %v", err)
		}
		for _, dir := range []string{usage, tmp} {
			if err := os.Chmod(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := isolateUsageCommand(command(), home, usage); !errors.Is(err, errQuotaIsolation) {
				t.Errorf("non-private directory %s: %v", dir, err)
			}
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
	})
	cmd := command()
	if err := isolateUsageCommand(cmd, home, usage); err == nil || !strings.Contains(err.Error(), "active encrypted account vault") || cmd.Path != "/bin/true" {
		t.Fatalf("unleased HOME: path %q, err %v", cmd.Path, err)
	}
}

// Run inside the existing opt-in scratch-vault test. No Google runtime or
// credentials are used; a local script exercises the compiled Seatbelt policy.
func checkQuotaSandboxDarwin(t *testing.T, home, scratch string) {
	t.Helper()
	usage, tmp := makeQuotaSandboxDirs(t, home)
	outside := filepath.Join(home, "not-in-usage-home")
	if err := os.WriteFile(outside, []byte("synthetic account sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(home, "profile", acpAppDataDir, quotaSignInFiles[0])
	history := filepath.Join(filepath.Dir(signIn), "history-fixture")
	if err := os.MkdirAll(filepath.Dir(signIn), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{signIn, history} {
		if err := os.WriteFile(path, []byte("synthetic sign-in"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(path) })
	}
	if err := linkQuotaSignIn(home, usage); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(scratch, "usage-fixture")
	const script = `#!/bin/sh
set -eu
[ "$1" = usage ] && [ "$2" = --json ]
[ "$PWD" = "$HOME" ] && [ "$CFFIXED_USER_HOME" = "$HOME" ]
[ "$TMPDIR" = "$HOME/tmp" ] && [ "$AGY_CLI_FORCE_FILE_TOKEN_STORAGE" = 1 ]
if /bin/cat "$DENIED_FILE" >/dev/null 2>&1; then echo unexpected-read; exit 41; fi
if ( : >> "$DENIED_FILE" ) 2>/dev/null; then echo unexpected-write; exit 42; fi
if /bin/cat "$DENIED_HISTORY" >/dev/null 2>&1; then echo unexpected-history-read; exit 43; fi
link="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
[ "$(/bin/cat "$link")" = "synthetic sign-in" ] || { echo sign-in-unreadable; exit 44; }
if ( : >> "$link" ) 2>/dev/null; then echo unexpected-sign-in-write; exit 45; fi
printf refreshed > "$link.tmp" && /bin/mv "$link.tmp" "$link"
printf ok > "$TMPDIR/inside"
/bin/cat "$TMPDIR/inside"
`
	if err := os.WriteFile(fixture, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fixture, "usage", "--json")
	cmd.Dir = usage
	cmd.Env = []string{"HOME=/ambient", "USERPROFILE=/ambient", "CFFIXED_USER_HOME=/ambient", "TMPDIR=/ambient", "TMP=/ambient", "TEMP=/ambient",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0", "AGY_ACP_FORCE_FILE_STORAGE=0", "AGY_CLI_DISABLE_AUTO_UPDATE=false", "SSH_CONNECTION=ambient", "XDG_CONFIG_HOME=/ambient", "XDG_TEST=/ambient", "DENIED_FILE=" + outside, "DENIED_HISTORY=" + history}
	if err := isolateUsageCommand(cmd, home, usage); err != nil {
		t.Fatal(err)
	}
	if cmd.Path != accountSandbox || cmd.Dir != usage || len(cmd.Args) < 4 || !slices.Equal(cmd.Args[len(cmd.Args)-3:], []string{fixture, "usage", "--json"}) {
		t.Fatalf("invalid sandbox wrapper: %q %q", cmd.Path, cmd.Args)
	}
	for _, param := range []string{"OWN_HOME=" + home, "USAGE_HOME=" + usage} {
		if !strings.Contains(strings.Join(cmd.Args, "\x00"), "-D\x00"+param+"\x00") {
			t.Fatalf("missing sandbox parameter %q", param)
		}
	}
	index := slices.Index(cmd.Args, "-p")
	const usageRule = `(deny file-read-data file-write*
  (require-all (subpath (param "OWN_HOME")) (require-not (subpath (param "USAGE_HOME")))))`
	if index < 0 || index+1 >= len(cmd.Args) || !strings.Contains(cmd.Args[index+1], usageRule) || !strings.Contains(cmd.Args[index+1], `"/usr/bin/security"`) {
		t.Fatal("missing usage or Keychain restriction")
	}
	wanted := map[string]string{"HOME": usage, "CFFIXED_USER_HOME": usage, "TMPDIR": tmp, "TMP": tmp, "TEMP": tmp,
		"SSH_CONNECTION": "127.0.0.1 0 127.0.0.1 0", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "1", "AGY_CLI_DISABLE_AUTO_UPDATE": "true", "XDG_CONFIG_HOME": filepath.Join(usage, ".config"),
		"XDG_DATA_HOME": filepath.Join(usage, ".local/share"), "XDG_CACHE_HOME": filepath.Join(usage, ".cache"), "XDG_STATE_HOME": filepath.Join(usage, ".local/state")}
	for _, entry := range cmd.Env {
		key, val, _ := strings.Cut(entry, "=")
		if want, ok := wanted[key]; ok {
			if val != want {
				t.Fatalf("unexpected sandbox environment value: %q", entry)
			}
			delete(wanted, key)
		} else if val == "/ambient" || key == "SSH_CONNECTION" || key == "AGY_ACP_FORCE_FILE_STORAGE" || key == "AGY_CLI_FORCE_FILE_TOKEN_STORAGE" {
			t.Fatalf("unexpected ambient or duplicate environment value: %q", entry)
		}
	}
	if len(wanted) != 0 {
		t.Fatalf("sandbox environment missing %v", wanted)
	}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "ok" {
		t.Fatalf("compiled usage Seatbelt policy failed: %v: %s", err, out)
	}
	if raw, err := os.ReadFile(signIn); err != nil || string(raw) != "synthetic sign-in" {
		t.Fatalf("usage changed the account's sign-in: %q %v", raw, err)
	}
}

func TestDarwinNativeQuotaProfileKeepsOldAccountsSeparate(t *testing.T) {
	m := NewManager(t.TempDir())
	m.pool.legacyLayoutFixture = true
	legacy, err := m.CreateAccount("Original")
	if err != nil {
		t.Fatal(err)
	}
	m.pool.legacyLayoutFixture = false
	newAccount, err := m.CreateAccount("New quota profile")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		native bool
	}{{legacy.ID, false}, {newAccount.ID, true}} {
		if err := m.SelectAccount(tc.id); err != nil {
			t.Fatal(err)
		}
		h, err := m.AccountForAction(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if h.ManagedNativeQuota() != tc.native || !h.ManagedQuota() {
			t.Fatal("wrong account layout")
		}
		args := h.agyArgs(nil, "--login")
		if tc.native {
			if !slices.Equal(args, []string{"acp", "--disable-telemetry", "--login"}) || filepath.Base(h.profileDir()) != ".gemini" || h.appDataDir() != "antigravity-cli" {
				t.Fatalf("native arguments or layout: %v", args)
			}
		} else if !slices.Contains(args, "--gemini-dir") || !slices.Contains(args, "--app-data-dir") {
			t.Fatalf("legacy arguments changed: %v", args)
		}
	}
}

func checkNativeQuotaSandboxDarwin(t *testing.T, home, scratch, sibling string) {
	t.Helper()
	profile := filepath.Join(home, ".gemini")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(profile, "synthetic")
	denied := filepath.Join(home, "unrelated")
	other := filepath.Join(sibling, "proof-native-scope")
	for _, f := range []string{own, denied, other} {
		if err := os.WriteFile(f, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	usage, tmp := makeQuotaSandboxDirs(t, home)
	fixturePath := filepath.Join(scratch, "native-quota-fixture")
	fixture := `#!/bin/sh
set -eu
[ "$1 $2" = "usage --json" ]
[ "$HOME" = "$CFFIXED_USER_HOME" ] && [ "$HOME" != "$PWD" ]
[ "$TMPDIR" = "$PWD/tmp" ] && [ "$AGY_CLI_FORCE_FILE_TOKEN_STORAGE" = 1 ]
[ -z "${GEMINI_HOME:-}" ] && [ -z "${SSH_CONNECTION:-}" ]
[ "$(/bin/cat "$HOME/.gemini/synthetic")" = synthetic ]
if /bin/cat "$HOME/unrelated" >/dev/null 2>&1; then exit 41; fi
if /bin/cat "$DENIED_SIBLING" >/dev/null 2>&1; then exit 42; fi
if /usr/bin/security help >/dev/null 2>&1; then exit 43; fi
printf ok > "$TMPDIR/result"
`
	if err := os.WriteFile(fixturePath, []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fixturePath, "usage", "--json")
	cmd.Dir = usage
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/outside", "GEMINI_HOME=/outside", "SSH_CONNECTION=outside", "DENIED_SIBLING=" + other}
	// Production strips Google's ambient profile overrides before wrapping.
	cmd.Env = (&Manager{}).environment(cmd.Env, tmp)
	if err := darwinNativeUsageCommand(cmd, home, usage); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native quota sandbox: %v %s", err, out)
	}
	login := exec.Command("/bin/true", "acp", "--login")
	login.Env = []string{"HOME=/outside", "SSH_CONNECTION=untrusted", "GEMINI_HOME=/outside"}
	if err := protectDarwinNativeAccount(login, home); err != nil || !slices.Contains(login.Env, "HOME="+home) || !slices.Contains(login.Env, quotaFileTokenEnv+"=1") {
		t.Fatalf("native login not tied to same profile: %v", err)
	}
	if err := protectDarwinNativeAccount(exec.Command("/bin/true", "acp", "--app_data_dir=/outside"), home); err == nil {
		t.Fatal("accepted a profile override")
	}
	if agy := os.Getenv("BOTSTEAM_TEST_SIGNED_OUT_AGY"); agy != "" {
		official := exec.Command(agy, "usage", "--json")
		official.Dir = usage
		official.Env = []string{"PATH=/usr/bin:/bin"}
		if err := darwinNativeUsageCommand(official, home, usage); err != nil {
			t.Fatal(err)
		}
		for i, x := range official.Args {
			if x == "-p" {
				official.Args[i+1] += "\n(deny network-outbound)"
				break
			}
		}
		if output, err := official.CombinedOutput(); err == nil || !strings.Contains(strings.ToLower(string(output)), "please sign in") {
			t.Fatalf("official usage did not report signed out with fresh encrypted HOME: %v", err)
		}
	}
}

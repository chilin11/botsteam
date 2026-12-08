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
	fixture := filepath.Join(scratch, "usage-fixture")
	const script = `#!/bin/sh
set -eu
[ "$1" = usage ] && [ "$2" = --json ]
[ "$PWD" = "$HOME" ] && [ "$CFFIXED_USER_HOME" = "$HOME" ]
[ "$TMPDIR" = "$HOME/tmp" ] && [ "$AGY_CLI_FORCE_FILE_TOKEN_STORAGE" = 1 ]
if /bin/cat "$DENIED_FILE" >/dev/null 2>&1; then echo unexpected-read; exit 41; fi
if ( : >> "$DENIED_FILE" ) 2>/dev/null; then echo unexpected-write; exit 42; fi
printf ok > "$TMPDIR/inside"
/bin/cat "$TMPDIR/inside"
`
	if err := os.WriteFile(fixture, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fixture, "usage", "--json")
	cmd.Dir = usage
	cmd.Env = []string{"HOME=/ambient", "USERPROFILE=/ambient", "CFFIXED_USER_HOME=/ambient", "TMPDIR=/ambient", "TMP=/ambient", "TEMP=/ambient",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0", "AGY_ACP_FORCE_FILE_STORAGE=0", "AGY_CLI_DISABLE_AUTO_UPDATE=false", "SSH_CONNECTION=ambient", "XDG_CONFIG_HOME=/ambient", "XDG_TEST=/ambient", "DENIED_FILE=" + outside}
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
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "1", "AGY_CLI_DISABLE_AUTO_UPDATE": "true", "XDG_CONFIG_HOME": filepath.Join(usage, ".config"),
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
}

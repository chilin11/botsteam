package plugins

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestPlatformExecutableRules(t *testing.T) {
	if runtime.GOOS == "windows" {
		if !commandExecutable("run.EXE", 0600) || commandExecutable("run.cmd", 0700) || commandExecutable("run.ps1", 0700) {
			t.Fatal("Windows must accept native exe without POSIX bits, not shell files")
		}
	} else if !commandExecutable("run", 0700) || commandExecutable("run.exe", 0600) {
		t.Fatal("POSIX must require execute bits")
	}
}

func TestPluginEnvironmentDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("BOTSTEAM_RUN_TOKEN", "private-fixture-token")
	home := t.TempDir()
	env := map[string]string{}
	for _, entry := range pluginEnvironment(home) {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
		if strings.Contains(entry, "private-fixture-token") {
			t.Fatal("host secret leaked to plugin")
		}
	}
	if env["HOME"] != home || env["TMPDIR"] != home {
		t.Fatal("plugin home/temp must be private")
	}
	if runtime.GOOS == "windows" {
		if env["SystemRoot"] != os.Getenv("SystemRoot") || env["SystemRoot"] == "" || env["TEMP"] != home || env["TMP"] != home || env["USERPROFILE"] != home || !strings.Contains(env["PATH"], "System32") {
			t.Fatalf("invalid Windows environment: %+v", env)
		}
	} else if env["PATH"] != "/usr/bin:/bin" {
		t.Fatal("unexpected POSIX PATH")
	}
}

package codequerydeps

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Explicit opt-in: real upstream downloads, no existing install or HOME used.
// BOTSTEAM_TEST_INSTALL=1 go test -run TestCleanInstall -timeout 35m -v ./internal/codequerydeps
func TestCleanInstall(t *testing.T) {
	if os.Getenv("BOTSTEAM_TEST_INSTALL") != "1" {
		t.Skip("opt-in network test")
	}
	for _, tc := range []struct {
		op    string
		progs map[string]string
	}{
		{"go_search", map[string]string{"go": "version", "gopls": "version"}},
		{"find_code", map[string]string{"ast-grep": "--version", "ast-grep-server": "--help", "uv": "--version"}},
		{"find_symbol", map[string]string{"serena": "--help", "uv": "--version", "ty": "--version"}},
	} {
		t.Run(tc.op, func(t *testing.T) {
			h := filepath.Join(t.TempDir(), "user home")
			if e := os.Mkdir(h, 0700); e != nil {
				t.Fatal(e)
			}
			t.Setenv("HOME", h)
			t.Setenv("USERPROFILE", h)
			t.Setenv("PATH", ".")
			t.Setenv("UV_INDEX_URL", "http://127.0.0.1:1")
			t.Setenv("GOPROXY", "http://127.0.0.1:1")
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
			defer cancel()
			if e := Ensure(ctx, tc.op); e != nil {
				t.Fatal(e)
			}
			bin := filepath.Join(h, ".botsteam", "code-tools", "bin")
			ents, e := os.ReadDir(bin)
			if e != nil || len(ents) != len(tc.progs) {
				t.Fatalf("unexpected bin: %v %v", ents, e)
			}
			for prog, arg := range tc.progs {
				cmd := exec.CommandContext(ctx, filepath.Join(bin, exe(prog)), arg)
				cmd.Dir = h
				cmd.Env = []string{"HOME=" + h, "USERPROFILE=" + h, "PATH=" + bin, "SystemRoot=" + windowsSystem(), "SERENA_HOME=" + filepath.Join(h, "serena")}
				b, e := cmd.CombinedOutput()
				if e != nil {
					t.Fatalf("%s: %v: %s", prog, e, b)
				}
				t.Logf("%s: %s", prog, strings.Split(string(b), "\n")[0])
			}
			if e = Ensure(ctx, tc.op); e != nil {
				t.Fatal(e)
			}
		})
	}
}

package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakePiScript writes dir/pi, a shell shim standing in for the Pi CLI: it
// re-executes this test binary with only helperTest selected and env=1 set, so
// the helper speaks Pi's RPC protocol without Node, credentials or network.
func fakePiScript(t *testing.T, dir, env, helperTest string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell to launch the test binary")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "pi")
	body := "#!/bin/sh\n" + env + "=1 exec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run=^" + helperTest + "$ -- \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return script
}

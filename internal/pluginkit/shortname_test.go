package pluginkit

import (
	"runtime"
	"testing"
)

func TestWindowsShortNameAliasesAreProtected(t *testing.T) {
	for _, name := range []string{"GIT~1", "git~1/hooks/pre-commit", "src/ENV~1.LOC", "CREDEN~1.JSO", "GI6B2F~1", "a/SSH~12/id_rsa"} {
		if got := Protected(name); got != (runtime.GOOS == "windows") {
			t.Errorf("Protected(%q) = %v on %s", name, got, runtime.GOOS)
		}
	}
	// Ordinary names, including ones with a tilde, stay visible everywhere.
	for _, name := range []string{"src/app.ts", "notes~draft.md", "~1", "file~.txt", "backup~1.tar.gz", "longbasename~1.txt", "a~1b.txt"} {
		if Protected(name) {
			t.Errorf("Protected(%q) = true", name)
		}
	}
}

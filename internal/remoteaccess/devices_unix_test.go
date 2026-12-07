//go:build !windows

package remoteaccess

import (
	"os"
	"testing"
)

func setTestFileVisibility(t *testing.T, path string, shared bool) {
	t.Helper()
	mode := os.FileMode(0600)
	if shared {
		mode = 0644
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

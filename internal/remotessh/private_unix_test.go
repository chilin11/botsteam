//go:build !windows

package remotessh

import (
	"os"
	"testing"
)

func preparePrivateTestDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
}

package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// An empty mountpoint can survive an eject. A reachable directory alone
// does not prove that the external filesystem is still there.
func checkStorage(path string) error {
	rest, ok := strings.CutPrefix(filepath.Clean(path), "/Volumes/")
	if !ok {
		return nil
	}
	name, _, _ := strings.Cut(rest, "/")
	mount := filepath.Join("/Volumes", name)
	a, err := os.Stat(mount)
	if err != nil || !a.IsDir() {
		return ErrUnavailable
	}
	b, err := os.Stat("/Volumes")
	if err != nil {
		return ErrUnavailable
	}
	if a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev {
		return ErrUnavailable
	}
	return nil
}

//go:build darwin || linux

package worktree

import (
	"golang.org/x/sys/unix"
	"os"
	"syscall"
)

func diskAvailable(dir string) (int64, error) {
	var s unix.Statfs_t
	err := unix.Statfs(dir, &s)
	return int64(s.Bavail) * int64(s.Bsize), err
}
func singleLink(file *os.File, info os.FileInfo) bool { return info.Sys().(*syscall.Stat_t).Nlink == 1 }

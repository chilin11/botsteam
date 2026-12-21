package api

import "golang.org/x/sys/unix"

func restoreRename(fd int, from string, dest int, to string, swap bool) error {
	flags := uint32(unix.RENAME_EXCL)
	if swap {
		flags = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(fd, from, dest, to, flags)
}

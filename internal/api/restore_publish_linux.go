package api

import "golang.org/x/sys/unix"

func restoreRename(fd int, from string, dest int, to string, swap bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if swap {
		flags = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(fd, from, dest, to, flags)
}

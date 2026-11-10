//go:build !windows

package api

import "syscall"

func makeFifoForTest(path string) error {
	return syscall.Mkfifo(path, 0o600)
}

//go:build !windows

package safefile

import "syscall"

// NONBLOCK avoids hangs if a regular file is raced into a FIFO or device.
const regularOpenFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

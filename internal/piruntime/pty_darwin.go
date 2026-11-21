//go:build darwin

package piruntime

import (
	"bytes"
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func ptyIoctl(fd int, req uint, arg uintptr) error {
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), arg); e != 0 {
		return e
	}
	return nil
}

// openPTY is posix_openpt + grantpt + unlockpt + ptsname for macOS.
func openPTY() (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master := os.NewFile(uintptr(fd), "/dev/ptmx")
	name := make([]byte, 128)
	if err = ptyIoctl(fd, unix.TIOCPTYGRANT, 0); err == nil {
		if err = ptyIoctl(fd, unix.TIOCPTYUNLK, 0); err == nil {
			err = ptyIoctl(fd, unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0])))
		}
	}
	end := bytes.IndexByte(name, 0)
	if err == nil && end <= 0 {
		err = errors.New("pseudo-terminal name unavailable")
	}
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	slave, err := os.OpenFile(string(name[:end]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

//go:build windows

package remotessh

import (
	"os"
	"runtime"
	"unsafe"

	"botsteam/internal/safefile"
	"golang.org/x/sys/windows"
)

// EnsurePrivateDirectory creates application storage with a protected DACL.
// Existing directories are checked, never silently repaired or trusted.
func EnsurePrivateDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sd, err := safefile.WindowsPrivateSecurityDescriptor()
	if err != nil {
		return err
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(name, &attrs)
	runtime.KeepAlive(sd)
	if err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return err
	}
	return checkPrivate(path, true)
}

func createPrivateFile(path string) (*os.File, error) {
	return safefile.CreatePrivateWindowsFile(path)
}

func checkPrivate(path string, dir bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return safefile.CheckPrivateWindowsPath(path, st, dir)
}

func publishPrivateFile(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// Windows does not expose directory fsync on a normal directory handle. Private
// file contents are Sync'd before publishPrivateFile uses write-through rename.
func syncDirectory(string) error { return nil }

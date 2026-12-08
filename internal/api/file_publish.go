package api

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"syscall"
)

func checkpointMode(mode os.FileMode) os.FileMode {
	if runtime.GOOS == "windows" {
		return mode | 0o200 // Keep the temporary checkpoint removable on failure.
	}
	return mode
}

// Keep the existing atomic replacement and never clear a target's read-only
// attribute. Windows can report a sharing conflict as Access Denied; don't
// claim a lock is certain when a directory ACL could also cause the failure.
func publishCheckpoint(root *os.Root, tmp, name string, mode os.FileMode) error {
	if runtime.GOOS == "windows" && mode&0o200 == 0 {
		return fs.ErrPermission
	}
	return root.Rename(tmp, name)
}

func windowsReplaceDenied(err error) bool {
	const sharingViolation, lockViolation = syscall.Errno(32), syscall.Errno(33)
	return runtime.GOOS == "windows" && (errors.Is(err, fs.ErrPermission) || errors.Is(err, sharingViolation) || errors.Is(err, lockViolation))
}

const windowsReplaceMessage = "Windows refused to replace the file; check whether it is read-only or open in another program, and verify your write permissions"

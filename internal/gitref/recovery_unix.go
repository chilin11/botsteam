//go:build darwin || linux

package gitref

import (
	"fmt"
	"os"
	"syscall"
)

func restoreFileID(_ string, info os.FileInfo) (string, error) {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}

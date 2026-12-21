//go:build unix

package engine

import (
	"os"
	"syscall"
)

func planningFileID(_ *os.File, info os.FileInfo) (uint64, uint64, error) {
	st := info.Sys().(*syscall.Stat_t)
	return uint64(st.Dev), uint64(st.Ino), nil
}

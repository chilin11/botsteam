//go:build !darwin && !linux && !windows

package worktree

import "os"

func diskAvailable(string) (int64, error)   { return 0, os.ErrInvalid }
func singleLink(*os.File, os.FileInfo) bool { return false }

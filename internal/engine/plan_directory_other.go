//go:build !unix && !windows

package engine

import "os"

func planningFileID(*os.File, os.FileInfo) (uint64, uint64, error) { return 0, 0, os.ErrInvalid }

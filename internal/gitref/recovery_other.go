//go:build !darwin && !linux && !windows

package gitref

import "os"

func restoreFileID(_ string, info os.FileInfo) (string, error) { return info.Name(), nil }

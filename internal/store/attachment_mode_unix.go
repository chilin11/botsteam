//go:build !windows

package store

import "os"

// privateAttachmentMode reports whether group/other have no access (0700 dir / 0600 file).
func privateAttachmentMode(mode os.FileMode) bool { return mode.Perm()&0077 == 0 }

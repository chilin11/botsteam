//go:build windows

package store

import "os"

// privateAttachmentMode: Windows has no POSIX permission bits (Go reports 0777/0666), so the
// mode cannot prove privacy. The attachment store lives beside the database in the per-user
// Electron appData directory, protected by the user profile ACL; symlink, regular-file and
// same-file checks still apply.
func privateAttachmentMode(os.FileMode) bool { return true }

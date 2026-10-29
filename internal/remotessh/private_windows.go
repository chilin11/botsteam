//go:build windows

package remotessh

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
)

// SFTP chmod is NOT an ACL substitute. This adapter only accepts an already
// protected, owner-only DACL. Provisioning/mutation remains fail-closed until a
// native Windows installation fixture validates inheritance and replacement.
func checkPrivate(path string, dir bool) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if st.IsDir() != dir || st.Mode()&os.ModeSymlink != 0 {
		return ErrEscape
	}
	sd, e := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return e
	}
	owner, _, e := sd.Owner()
	if e != nil {
		return e
	}
	token, e := windows.OpenCurrentProcessToken()
	if e != nil {
		return e
	}
	defer token.Close()
	user, e := token.GetTokenUser()
	if e != nil {
		return e
	}
	if !owner.Equals(user.User.Sid) {
		return fmt.Errorf("private storage owner SID mismatch")
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil {
		return fmt.Errorf("private storage requires restrictive DACL")
	}
	// Do not invent ready from chmod or an unreviewed ACL parser.
	return fmt.Errorf("%w: windows_private_dacl_validation_pending", ErrUnsupported)
}
func syncDirectory(string) error {
	return fmt.Errorf("%w: windows_atomic_publish_validation_pending", ErrUnsupported)
}

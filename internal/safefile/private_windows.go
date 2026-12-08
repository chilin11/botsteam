//go:build windows

package safefile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errUnsafePrivatePath = errors.New("unsafe private file or directory")

// Both directories and files must name the current user explicitly: an elevated
// Windows token can otherwise default new file ownership to Administrators.
func WindowsPrivateSecurityDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	return windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
}

func openPrivateFile(path string) (*os.File, error) { return CreatePrivateWindowsFile(path) }

// Create the owner and protected DACL atomically with the new file. Never open,
// truncate or silently repair an existing path (including a reparse point).
func CreatePrivateWindowsFile(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	sd, err := WindowsPrivateSecurityDescriptor()
	if err != nil {
		return nil, err
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, &attrs, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	runtime.KeepAlive(sd)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// CheckPrivateWindowsPath verifies the owner, DACL and non-reparse type.
// SYSTEM and Administrators are allowed, as local administrators are not an
// OS isolation boundary. Other accounts must have no effective allow ACE.
func CheckPrivateWindowsPath(path string, st os.FileInfo, dir bool) error {
	if st == nil || st.IsDir() != dir || st.Mode()&os.ModeSymlink != 0 || (!dir && !st.Mode().IsRegular()) {
		return errUnsafePrivatePath
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errUnsafePrivatePath
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	// Files written by child processes (pi.exe session logs, `pi mcp login`
	// tokens) get the token's default owner, which for an elevated
	// administrator is BUILTIN\Administrators. An elevated process already holds
	// that group's rights, so this owner is not a weaker boundary than the user.
	adminOwner := owner != nil && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && token.IsElevated()
	if owner == nil || !owner.Equals(user.User.Sid) && !adminOwner {
		return fmt.Errorf("private storage owner SID mismatch")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return fmt.Errorf("private storage requires a non-null DACL")
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace == nil {
			return fmt.Errorf("invalid private storage ACE")
		}
		// A directory's inherit-only rules can grant access to its future children.
		if !dir && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if ace.Mask == 0 {
				continue
			}
			if uintptr(ace.Header.AceSize) < unsafe.Offsetof(ace.SidStart)+8 {
				return fmt.Errorf("invalid private storage ACE size")
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !sid.IsValid() || uintptr(ace.Header.AceSize) < unsafe.Offsetof(ace.SidStart)+uintptr(sid.Len()) {
				return fmt.Errorf("invalid private storage SID")
			}
			if !sid.Equals(owner) && !sid.Equals(user.User.Sid) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
				return fmt.Errorf("private storage DACL grants another account access")
			}
		default:
			return fmt.Errorf("unsupported private storage ACE type")
		}
	}
	return nil
}

func makePrivateDir(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sd, err := WindowsPrivateSecurityDescriptor()
	if err != nil {
		return err
	}
	attr := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(name, &attr)
	runtime.KeepAlive(sd)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

func CheckPrivateDir(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return CheckPrivateWindowsPath(path, st, true)
}

func PrivateRegular(path string, st os.FileInfo) bool {
	return CheckPrivateWindowsPath(path, st, false) == nil
}

// CreatePrivateTemp creates a new, private sibling before writing any data.
// The protected DACL does not rely on a POSIX mode or the parent ACL.
func CreatePrivateTemp(dir, prefix string) (*os.File, error) {
	for range 10 {
		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}
		f, err := CreatePrivateWindowsFile(filepath.Join(dir, prefix+hex.EncodeToString(suffix[:])))
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, os.ErrExist
}

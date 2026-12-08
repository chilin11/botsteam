package acp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errUnsafeAccountLog = errors.New("Antigravity sign-in identity could not be confirmed from a private account log")

func readAccountLogDir(dir string) ([]os.DirEntry, func(), error) {
	pins, err := windowsPinDirs(dir, windowsVaultShare)
	if err != nil {
		return nil, nil, err
	}
	close := func() { windowsCloseFiles(pins) }
	f, _, err := windowsOpenPath(dir, true, windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY, windowsVaultShare)
	if err != nil {
		close()
		return nil, nil, err
	}
	defer f.Close()
	if !privateWindowsLogHandle(f, true) {
		close()
		return nil, nil, errUnsafeAccountLog
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		close()
		return nil, nil, err
	}
	return entries, close, nil
}

func openAccountLog(dir, name string) (*os.File, error) {
	f, _, err := windowsOpenPath(filepath.Join(dir, name), false, windows.GENERIC_READ, windowsVaultShare)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if !privateWindowsLogHandle(f, false) || windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil || info.NumberOfLinks != 1 {
		_ = f.Close()
		return nil, errUnsafeAccountLog
	}
	return f, nil
}

// Validate ownership and effective allow ACEs on the very handle used for
// reading, not on a path that could name a different file at check time.
func privateWindowsLogHandle(f *os.File, dir bool) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil || !owner.Equals(user.User.Sid) && !(token.IsElevated() && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil {
			return false
		}
		if (!dir && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0) || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		off := unsafe.Offsetof(ace.SidStart)
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || uintptr(ace.Header.AceSize) < off+8 {
			return false
		}
		if ace.Mask == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || uintptr(ace.Header.AceSize) < off+uintptr(sid.Len()) ||
			(!sid.Equals(user.User.Sid) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
			return false
		}
	}
	return true
}

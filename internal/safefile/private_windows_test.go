package safefile

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateDirectoryRejectsInheritOnlyGrantsToOtherAccounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	if err := EnsurePrivateDir(path); err != nil {
		t.Fatal(err)
	}
	sd, err := WindowsPrivateSecurityDescriptor()
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	// Everyone has no direct access to the directory, but newly created
	// files and subdirectories would inherit this read grant.
	bad, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + owner.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICIIO;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := bad.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivateDir(path); err == nil {
		t.Fatal("accepted inherit-only Everyone read access in a private directory")
	}
}

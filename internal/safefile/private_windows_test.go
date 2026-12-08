package safefile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A file created by a child process (os.Create, not CreatePrivateWindowsFile)
// gets the token's default owner: BUILTIN\Administrators when elevated.
func TestWindowsPrivateFileFromChildProcessIsAcceptedEvenWhenElevated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckPrivateWindowsPath(path, st, false); err != nil {
		t.Fatalf("inherited private file rejected (elevated=%v): %v", windows.GetCurrentProcessToken().IsElevated(), err)
	}
	// A grant to another account is still refused.
	bad, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, _ := bad.DACL()
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err = CheckPrivateWindowsPath(path, st, false); err == nil {
		t.Fatal("accepted Everyone read access on a private file")
	}
}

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

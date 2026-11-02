package remotessh

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func testSetPrivateACL(t *testing.T, path string, public bool) {
	t.Helper()
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sddl := "O:" + user.User.Sid.String() + "D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if public {
		sddl += "(A;;FR;;;WD)"
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func preparePrivateTestDir(t *testing.T, dir string) { testSetPrivateACL(t, dir, false) }

func TestWindowsPrivateACLAndTrustReplacement(t *testing.T) {
	dir := t.TempDir()
	preparePrivateTestDir(t, dir)
	if err := checkPrivate(dir, true); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "known_hosts")
	if err := atomicPrivateWrite(file, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivate(file, false); err != nil {
		t.Fatal(err)
	}
	if err := atomicPrivateWrite(file, []byte("second")); err != nil {
		t.Fatalf("replace: %v", err)
	}
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "second" {
		t.Fatalf("content: %q %v", b, err)
	}
	testSetPrivateACL(t, file, true)
	if err := checkPrivate(file, false); err == nil {
		t.Fatal("accepted Everyone read access")
	}
	if _, err := OpenTrustStore(file); err == nil {
		t.Fatal("opened public trust store")
	}
}

func TestWindowsCreatesProtectedTrustDirectory(t *testing.T) {
	parent := t.TempDir()
	testSetPrivateACL(t, parent, true)
	dir := filepath.Join(parent, "ssh")
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatalf("reopen private directory: %v", err)
	}
	path := filepath.Join(dir, "known_hosts")
	if _, err := OpenTrustStore(path); err != nil {
		t.Fatal(err)
	}
	if err := atomicPrivateWrite(path, []byte("")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenTrustStore(path); err != nil {
		t.Fatalf("restart: %v", err)
	}
	testSetPrivateACL(t, dir, true)
	if err := EnsurePrivateDirectory(dir); err == nil {
		t.Fatal("silently trusted an existing public directory")
	}
}

func TestWindowsPrivateFileCreationIsProtectedAndExclusive(t *testing.T) {
	dir := t.TempDir()
	preparePrivateTestDir(t, dir)
	path := filepath.Join(dir, "private-file")
	f, err := createPrivateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.WriteString("unchanged"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = checkPrivate(path, false); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("new private file must have a protected DACL: control=%v err=%v", control, err)
	}
	other, err := createPrivateFile(path)
	if other != nil {
		other.Close()
	}
	if !os.IsExist(err) {
		t.Fatalf("existing file was not rejected: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "unchanged" {
		t.Fatalf("exclusive create modified existing content: %q %v", data, err)
	}
}

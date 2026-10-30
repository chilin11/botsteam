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
	if err := os.WriteFile(file, []byte("first"), 0600); err != nil {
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

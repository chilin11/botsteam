package safefile

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenRegularConfinesIdentityAndType(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := OpenRegular(root, "note")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(b) != "hello" {
		t.Fatalf("read: %q %v", b, err)
	}
	for _, name := range []string{".", "../outside", "missing"} {
		f, err := OpenRegular(root, name)
		if f != nil {
			f.Close()
		}
		if err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := os.Symlink("note", filepath.Join(dir, "link")); err != nil {
		t.Logf("symlink unavailable: %v", err)
		return
	}
	if f, err := OpenRegular(root, "link"); err == nil {
		f.Close()
		t.Fatal("accepted symlink")
	}
}

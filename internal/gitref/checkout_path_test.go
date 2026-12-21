package gitref

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckoutGitPathSpelling(t *testing.T) {
	root, err := filepath.EvalSymlinks(initTestRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	want, dir, err := InspectCheckout(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{filepath.ToSlash(root), filepath.ToSlash(dir), dir, want.Head[:40], ""}
	if runtime.GOOS == "windows" {
		lines[0] = strings.ToLower(lines[0])
		lines[1] = strings.ToUpper(lines[1])
		if SamePath(root+`\Missing`, root+`\missing`) {
			t.Fatal("case alias without identity")
		}
	}
	got, native, err := parseCheckout(root, []byte(strings.Join(lines, "\r\n")))
	if err != nil || native != dir || got != want {
		t.Fatal(got, native, err)
	}
	lines[0] = t.TempDir()
	if _, _, err = parseCheckout(root, []byte(strings.Join(lines, "\r\n"))); err == nil {
		t.Fatal("accepted different root")
	}
}

func TestCheckoutDirectoryReplacement(t *testing.T) {
	root := initTestRepo(t)
	before, _, err := InspectCheckout(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".git")
	if err = os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.CopyFS(dir, os.DirFS(dir+"-old")); err != nil {
		t.Fatal(err)
	}
	after, _, err := InspectCheckout(t.Context(), root)
	if err != nil || after.Identity == before.Identity {
		t.Fatal("same-path replacement", after, err)
	}
}

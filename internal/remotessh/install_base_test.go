package remotessh

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

type baseFixture struct {
	files  fstest.MapFS
	writes int
}

func (f *baseFixture) Lstat(p string) (os.FileInfo, error) {
	return f.files.Stat(strings.TrimPrefix(p, "/"))
}
func (f *baseFixture) RealPath(p string) (string, error) { return p, nil }
func (f *baseFixture) Mkdir(p string) error {
	key := strings.TrimPrefix(p, "/")
	if _, ok := f.files[key]; ok {
		return os.ErrExist
	}
	f.writes++
	f.files[key] = &fstest.MapFile{Mode: os.ModeDir | 0755}
	return nil
}
func (f *baseFixture) Chmod(p string, mode os.FileMode) error {
	f.writes++
	f.files[strings.TrimPrefix(p, "/")].Mode = os.ModeDir | mode
	return nil
}
func newBaseFixture() *baseFixture {
	return &baseFixture{files: fstest.MapFS{"home": {Mode: os.ModeDir | 0755}, "home/chi": {Mode: os.ModeDir | 0755}}}
}
func TestInstallBaseCreationIsSeparateAndNeverRepairsExistingPaths(t *testing.T) {
	const base = "/home/chi/.botsteam-remote"
	f := newBaseFixture()
	missing, err := inspectInstallBase(f, base)
	if err != nil || !missing || f.writes != 0 {
		t.Fatalf("pre-consent inspection: %v %v %d", missing, err, f.writes)
	}
	if err = createInstallBase(f, base); err != nil {
		t.Fatal(err)
	}
	st, _ := f.Lstat(base)
	if st.Mode().Perm() != 0700 || f.writes != 2 {
		t.Fatal("new base not private")
	}
	if err = createInstallBase(f, base); err == nil || f.writes != 2 {
		t.Fatal("adopted/repaired a path appearing after approval")
	}
	for _, mode := range []os.FileMode{os.ModeDir | 0755, os.ModeSymlink | 0700, 0600} {
		f := newBaseFixture()
		f.files["home/chi/.botsteam-remote"] = &fstest.MapFile{Mode: mode}
		if _, err := inspectInstallBase(f, base); err == nil || f.writes != 0 {
			t.Fatalf("unsafe existing mode accepted: %v", mode)
		}
	}
	f = newBaseFixture()
	f.files["home/chi"].Mode = os.ModeDir | 0777
	if _, err := inspectInstallBase(f, base); err == nil {
		t.Fatal("shared writable parent accepted")
	}
	f = newBaseFixture()
	if _, err := inspectInstallBase(f, "/home/chi/missing/child"); err == nil || f.writes != 0 {
		t.Fatal("recursively created missing ancestors")
	}
}
func TestBrowseEmptyStartsAtActualAccountHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := browse("")
	if err != nil {
		t.Fatal(err)
	}
	var result BrowseResult
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(home)
	if result.Path != canonical || len(result.Entries) != 1 || result.Entries[0] != "project" {
		t.Fatalf("not account home: %+v", result)
	}
}

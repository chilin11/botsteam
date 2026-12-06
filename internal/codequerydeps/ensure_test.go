package codequerydeps

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOperationAndCancellation(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	for _, op := range []string{"", "go", "go_search;id", "find_code_by_rule/foo"} {
		if Ensure(t.Context(), op) == nil {
			t.Errorf("accepted %q", op)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(Ensure(ctx, "go_search"), context.Canceled) {
		t.Fatal("did not cancel")
	}
	ents, _ := os.ReadDir(h)
	if len(ents) != 0 {
		t.Fatal("unexpected filesystem changes")
	}
}
func TestTrustAndPins(t *testing.T) {
	for _, s := range []string{"http://github.com/foo", "https://github.com.evil.test/x", "file:///tmp/local", "https://github.com@evil.test/x", "https://github.com:1234/a"} {
		u, _ := url.Parse(s)
		if official(u) {
			t.Errorf("trusted %s", s)
		}
	}
	valid := func(s string) bool { b, e := hex.DecodeString(s); return e == nil && len(b) == 32 }
	for host, p := range hosts {
		for _, s := range []string{p.goHash, p.uvHash, p.astHash} {
			if !valid(s) {
				t.Fatal(host, s)
			}
		}
		for _, kind := range []string{"ast", "serena"} {
			seen := map[string]bool{}
			for _, part := range []string{"common", p.triple} {
				b, e := pins.ReadFile("pins/" + kind + "-" + part + ".lock")
				if e != nil {
					t.Fatal(e)
				}
				for _, row := range strings.Split(strings.TrimSpace(string(b)), "\n") {
					h, r, ok := strings.Cut(row, " ")
					file := filepath.Base(r)
					if !ok || !valid(h) || file == "." || strings.ContainsAny(r, "?# :\\") || strings.Contains(r, "..") || seen[file] {
						t.Fatalf("invalid lock: %s %s", host, file)
					}
					seen[file] = true
				}
			}
		}
	}
}
func TestPrivateEnvironment(t *testing.T) {
	for _, k := range []string{"PATH", "PIP_INDEX_URL", "GOAUTH", "GOPROXY", "UV_INDEX_URL", "SSH_AUTH_SOCK", "PYTHONPATH", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(k, "untrusted-marker")
	}
	i := installer{root: t.TempDir(), work: t.TempDir()}
	env := strings.Join(i.env(), "\n")
	if strings.Contains(env, "untrusted-marker") || !strings.Contains(env, "GOVCS=*:off") || !strings.Contains(env, "GOTOOLCHAIN=local") || !strings.Contains(env, "PATH="+filepath.Join(i.root, "bin")) {
		t.Fatal("unsafe installer environment")
	}
}
func TestCacheRefusesDirectoryLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may need elevation")
	}
	h, d := t.TempDir(), t.TempDir()
	t.Setenv("HOME", h)
	if e := os.Symlink(d, filepath.Join(h, ".botsteam")); e != nil {
		t.Fatal(e)
	}
	if Ensure(t.Context(), "find_code") == nil {
		t.Fatal("followed cache symlink")
	}
	ents, _ := os.ReadDir(d)
	if len(ents) != 0 {
		t.Fatal("wrote through link")
	}
}
func TestCancelledWaitForInstallLock(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	root := filepath.Join(h, ".botsteam", "code-tools")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	f, e := os.Create(filepath.Join(root, "install.lock"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if ok, e := tryLock(f); e != nil || !ok {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if e = Ensure(ctx, "find_symbol"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(root, "install.tmp")); !os.IsNotExist(e) {
		t.Fatal("install started while locked")
	}
}
func TestPublishOnlyAfterSuccessfulBuild(t *testing.T) {
	i := installer{root: t.TempDir(), work: t.TempDir()}
	for _, d := range []string{"pkg", "bin"} {
		if e := os.Mkdir(filepath.Join(i.root, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	builds := 0
	build := func(d string) error {
		builds++
		e := os.WriteFile(filepath.Join(d, exe("test")), []byte("fixed"), 0700)
		if e != nil {
			return e
		}
		if builds == 1 {
			return errors.New("injected failure")
		}
		return nil
	}
	for n := 0; n < 3; n++ {
		_, e := i.component("test-1", "test", exe("test"), build)
		if n == 0 && (e == nil || regular(i.bin("test"))) {
			t.Fatal("published failed install")
		}
		if n > 0 && (e != nil || !regular(i.bin("test"))) {
			t.Fatal(e)
		}
	}
	if builds != 2 {
		t.Fatalf("built %d times", builds)
	}
}

type reply func(*http.Request) (*http.Response, error)

func (f reply) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestDownloadVerifiesDigest(t *testing.T) {
	old := downloads
	defer func() { downloads = old }()
	const body = "golden"
	downloads = &http.Client{Transport: reply(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	i := installer{ctx: t.Context(), work: t.TempDir()}
	if _, e := i.fetch("https://github.com/a", strings.Repeat("0", 64)); e == nil {
		t.Fatal("accepted wrong digest")
	}
	ents, _ := os.ReadDir(i.work)
	if len(ents) != 0 {
		t.Fatal("retained failed download")
	}
	if _, e := i.fetch("https://github.com/a", fmt.Sprintf("%x", sha256.Sum256([]byte(body)))); e != nil {
		t.Fatal(e)
	}
}
func TestRejectArchiveTraversalAndLinks(t *testing.T) {
	for _, tc := range []struct {
		n string
		m os.FileMode
	}{{"../escape", 0600}, {"/escape", 0600}, {"x", os.ModeSymlink | 0777}} {
		d := t.TempDir()
		file, e := os.Create(filepath.Join(d, "a.zip"))
		if e != nil {
			t.Fatal(e)
		}
		z := zip.NewWriter(file)
		h := &zip.FileHeader{Name: tc.n}
		h.SetMode(tc.m)
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		fmt.Fprint(w, "escape")
		z.Close()
		file.Close()
		if e := unpack(t.Context(), file.Name(), ".zip", filepath.Join(d, "sub"), "", ""); e == nil {
			t.Fatal("extracted unsafe member")
		}
		if regular(filepath.Join(d, "escape")) {
			t.Fatal("escaped destination")
		}
	}
}

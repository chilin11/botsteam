package api

import (
	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoteLoopbackURLMapsOnlyLoopbackToSameRemotePort(t *testing.T) {
	asked := []int{}
	same := func(port int) (int, error) { asked = append(asked, port); return port, nil }
	moved := func(port int) (int, error) { asked = append(asked, port); return 52134, nil }
	cases := []struct {
		raw, want string
		ensure    func(int) (int, error)
		ok        bool
	}{
		{"http://localhost:3000/app?x=1#top", "http://localhost:3000/app?x=1#top", same, true},
		{"http://127.0.0.1:5173/", "http://127.0.0.1:5173/", same, true},
		{"http://localhost:3000/login", "http://localhost:52134/login", moved, true},
		{"http://[::1]:8080/a", "http://127.0.0.1:8080/a", same, true},
		{"http://127.0.0.2:8080/", "http://127.0.0.1:8080/", same, true},
		{"https://localhost/", "https://localhost/", same, true},
		{"http://localhost/", "http://localhost:52134/", moved, true},
		{"https://example.com/docs", "https://example.com/docs", same, false},
		{"http://192.168.1.5:3000/", "http://192.168.1.5:3000/", same, false},
		{"about:blank", "about:blank", same, false},
		{"file:///etc/passwd", "file:///etc/passwd", same, false},
		{"http://user:pw@localhost:3000/", "http://user:pw@localhost:3000/", same, false},
	}
	for _, tc := range cases {
		got, ok, err := remoteLoopbackURL(tc.raw, tc.ensure)
		if err != nil || ok != tc.ok || got != tc.want {
			t.Fatalf("%s => %q ok=%v err=%v, want %q ok=%v", tc.raw, got, ok, err, tc.want, tc.ok)
		}
	}
	if want := []int{3000, 5173, 3000, 8080, 8080, 443, 80}; len(asked) != len(want) {
		t.Fatalf("ensured ports = %v, want %v (non-loopback must not forward)", asked, want)
	}
}

func TestRemoteLoopbackURLFailsClosed(t *testing.T) {
	got, ok, err := remoteLoopbackURL("http://localhost:3000/", func(int) (int, error) { return 0, errors.New("offline") })
	if !ok || err == nil || got != "" {
		t.Fatalf("got %q ok=%v err=%v; a failed forward must never fall back to this machine", got, ok, err)
	}
}

func TestEnsureForwardRequiresConnectedRemoteProject(t *testing.T) {
	var none *RemoteService
	if _, err := none.ensureForward(&core.Project{ID: "p"}, "scope", 3000); err == nil {
		t.Fatal("nil remote service forwarded")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "trust.json")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ensureForward(&core.Project{ID: "local", RootPath: dir}, "scope", 3000); !errors.Is(err, remotessh.ErrOffline) {
		t.Fatalf("local project err = %v", err)
	}
	remote := &core.Project{ID: "remote", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "never-connected"}}
	if _, err := svc.ensureForward(remote, "scope", 3000); !errors.Is(err, remotessh.ErrOffline) {
		t.Fatalf("disconnected remote project err = %v", err)
	}
}

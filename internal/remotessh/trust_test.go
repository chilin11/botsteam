package remotessh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// The application must restart with an existing trust file: pinned keys stay
// trusted, other keys stay blocked, and nothing is reinitialized.
func TestTrustStoreReopensAfterRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ssh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	preparePrivateTestDir(t, dir)
	path := filepath.Join(dir, "known_hosts")
	first, err := OpenTrustStore(path)
	if err != nil || !first.Initialized {
		t.Fatalf("first open: %v initialized=%v", err, first != nil && first.Initialized)
	}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	key := testHostKey(t)
	if err = first.Accept("127.0.0.1:2222", addr, key); err != nil {
		t.Fatal(err)
	}
	second, err := OpenTrustStore(path)
	if err != nil {
		t.Fatalf("reopen existing trust store: %v", err)
	}
	if second.Initialized {
		t.Fatal("existing trust store must not be reinitialized")
	}
	if _, unknown, err := second.Check("127.0.0.1:2222", addr, key); err != nil || unknown {
		t.Fatalf("pinned key after restart: unknown=%v err=%v", unknown, err)
	}
	if _, _, err := second.Check("127.0.0.1:2222", addr, testHostKey(t)); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("changed key must stay blocked after restart, got %v", err)
	}
}

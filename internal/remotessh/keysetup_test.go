//go:build linux || darwin

package remotessh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func privateTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestClientKeyPathRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", "../x", "a/b", "a b", strings.Repeat("a", 97)} {
		if _, err := ClientKeyPath("/tmp/keys", name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if _, err := ClientKeyPath("relative", "ok"); err == nil {
		t.Fatal("accepted a relative directory")
	}
	if got, _ := ClientKeyPath("/tmp/keys", "ssh_1"); got != "/tmp/keys/ssh_1_ed25519" {
		t.Fatal(got)
	}
}

func TestClientKeyEncryptedAndPlain(t *testing.T) {
	dir := filepath.Join(privateTemp(t), "keys")
	key, err := CreateClientKey(dir, "ssh_enc", []byte("random-passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	if !key.Encrypted || !strings.HasPrefix(key.AuthorizedLine, "ssh-ed25519 ") || !strings.HasSuffix(key.AuthorizedLine, " botsteam-ssh_enc") || !strings.HasPrefix(key.Fingerprint, "SHA256:") {
		t.Fatalf("%+v", key)
	}
	if info, _ := os.Stat(key.Path); info.Mode().Perm() != 0600 {
		t.Fatalf("key mode %v", info.Mode())
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0700 {
		t.Fatalf("key dir mode %v", info.Mode())
	}
	for _, pass := range [][]byte{nil, []byte("wrong")} {
		if _, err = LoadClientKey(key.Path, pass); !errors.Is(err, ErrClientKeyLocked) {
			t.Fatalf("passphrase %q: %v", pass, err)
		}
	}
	again, err := LoadClientKey(key.Path, []byte("random-passphrase"))
	if err != nil || again != key {
		t.Fatalf("reload: %+v %v", again, err)
	}
	plain, err := CreateClientKey(dir, "ssh_plain", nil)
	if err != nil || plain.Encrypted {
		t.Fatalf("plain: %+v %v", plain, err)
	}
	if got, err := LoadClientKey(plain.Path, nil); err != nil || got.Fingerprint != plain.Fingerprint {
		t.Fatalf("plain reload: %+v %v", got, err)
	}
	// Replacing a key changes its identity atomically.
	replaced, err := CreateClientKey(dir, "ssh_enc", []byte("other"))
	if err != nil || replaced.Fingerprint == key.Fingerprint {
		t.Fatalf("replace: %+v %v", replaced, err)
	}
	if err = os.Chmod(plain.Path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadClientKey(plain.Path, nil); err == nil {
		t.Fatal("a group/world-readable key must be refused")
	}
}

func runAuthorize(t *testing.T, home, line string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "sh -c '"+authorizeScript+"'")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	cmd.Stdin = strings.NewReader(line + "\n")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestAuthorizeScriptIsIdempotentAndConservative(t *testing.T) {
	if strings.Contains(authorizeScript, "'") {
		t.Fatal("script must be embeddable in single quotes")
	}
	home := privateTemp(t)
	line := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeKeyForTestOnly000000000000000000000000 botsteam-x"
	if out, err := runAuthorize(t, home, line); err != nil || out != "added" {
		t.Fatalf("first: %q %v", out, err)
	}
	if out, err := runAuthorize(t, home, line); err != nil || out != "present" {
		t.Fatalf("second: %q %v", out, err)
	}
	d, f := filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh", "authorized_keys")
	if info, _ := os.Stat(d); info.Mode().Perm() != 0700 {
		t.Fatalf(".ssh mode %v", info.Mode())
	}
	if info, _ := os.Stat(f); info.Mode().Perm() != 0600 {
		t.Fatalf("authorized_keys mode %v", info.Mode())
	}
	if data, _ := os.ReadFile(f); string(data) != line+"\n" {
		t.Fatalf("content %q", data)
	}

	// Existing file: keep its mode and content, add a separating newline.
	other := privateTemp(t)
	os.Mkdir(filepath.Join(other, ".ssh"), 0755)
	existing := filepath.Join(other, ".ssh", "authorized_keys")
	os.WriteFile(existing, []byte("ssh-rsa AAAA existing-user-key"), 0644)
	os.Chmod(existing, 0644)
	if out, err := runAuthorize(t, other, line); err != nil || out != "added" {
		t.Fatalf("existing: %q %v", out, err)
	}
	if data, _ := os.ReadFile(existing); string(data) != "ssh-rsa AAAA existing-user-key\n"+line+"\n" {
		t.Fatalf("existing content %q", data)
	}
	if info, _ := os.Stat(existing); info.Mode().Perm() != 0644 {
		t.Fatalf("existing mode changed: %v", info.Mode())
	}
	if info, _ := os.Stat(filepath.Join(other, ".ssh")); info.Mode().Perm() != 0755 {
		t.Fatalf("existing .ssh mode changed: %v", info.Mode())
	}

	// Anything that is not one ed25519 key line is refused without writing.
	third := privateTemp(t)
	if out, err := runAuthorize(t, third, "ssh-rsa AAAA x"); err == nil || out == "added" {
		t.Fatalf("non-ed25519 accepted: %q", out)
	}
	if _, err := os.Stat(filepath.Join(third, ".ssh", "authorized_keys")); !os.IsNotExist(err) {
		t.Fatal("refused key still created authorized_keys")
	}
}

func TestTrustFingerprintsForTarget(t *testing.T) {
	dir := privateTemp(t)
	store, err := OpenTrustStore(filepath.Join(dir, "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	public, _, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := ssh.NewPublicKey(public)
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	if err = store.Accept("127.0.0.1:2222", addr, key); err != nil {
		t.Fatal(err)
	}
	got, err := store.Fingerprints("127.0.0.1:2222")
	if err != nil || len(got) != 1 || got[0] != ssh.FingerprintSHA256(key) {
		t.Fatalf("%v %v", got, err)
	}
	if other, _ := store.Fingerprints("127.0.0.1:22"); len(other) != 0 {
		t.Fatalf("other port matched: %v", other)
	}
}

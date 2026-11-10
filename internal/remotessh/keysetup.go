package remotessh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Passwordless setup, like `ssh-copy-id`: after the user logs in with a
// password once, the app creates its OWN ed25519 identity for that host
// profile, appends the public key to the remote ~/.ssh/authorized_keys over the
// already verified connection, proves a key-only login works, and only then
// switches the profile to key authentication. No login password needs to be
// stored. The private key is a 0600 file in the app's private SSH directory,
// encrypted with a random passphrase that lives in the desktop credential vault
// (Electron safeStorage), so a copied key file alone cannot sign in.

// ClientKey is one app-owned identity.
type ClientKey struct {
	Path           string `json:"path"`
	AuthorizedLine string `json:"authorized_line"`
	Fingerprint    string `json:"fingerprint"`
	Encrypted      bool   `json:"encrypted"`
}

// ErrClientKeyLocked means the key file exists but its passphrase is missing
// or wrong; callers must preserve it, not silently replace the identity.
var ErrClientKeyLocked = errors.New("client key passphrase unavailable")

var clientKeyName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)

// ClientKeyPath is the deterministic private key path for name.
func ClientKeyPath(dir, name string) (string, error) {
	if !filepath.IsAbs(dir) || !clientKeyName.MatchString(name) {
		return "", errors.New("invalid client key location")
	}
	return filepath.Join(dir, name+"_ed25519"), nil
}

// LoadClientKey opens an existing identity with passphrase (empty for an
// unencrypted key).
func LoadClientKey(path string, passphrase []byte) (ClientKey, error) {
	if err := checkPrivate(path, false); err != nil {
		return ClientKey{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 64*1024 {
		return ClientKey{}, errors.New("client key unreadable")
	}
	defer clear(data)
	signer, err := ssh.ParsePrivateKey(data)
	encrypted := false
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if len(passphrase) == 0 {
			return ClientKey{}, ErrClientKeyLocked
		}
		encrypted = true
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
		if err != nil {
			return ClientKey{}, ErrClientKeyLocked
		}
	} else if err != nil {
		return ClientKey{}, errors.New("client key is invalid")
	}
	name := strings.TrimSuffix(filepath.Base(path), "_ed25519")
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " botsteam-" + name
	return ClientKey{Path: path, AuthorizedLine: line, Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()), Encrypted: encrypted}, nil
}

// CreateClientKey writes a fresh ed25519 identity for name, encrypted with
// passphrase when one is given, replacing any previous file atomically.
func CreateClientKey(dir, name string, passphrase []byte) (ClientKey, error) {
	path, err := ClientKeyPath(dir, name)
	if err != nil {
		return ClientKey{}, err
	}
	if err = EnsurePrivateDirectory(dir); err != nil {
		return ClientKey{}, err
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return ClientKey{}, err
	}
	var block *pem.Block
	if len(passphrase) > 0 {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(private, "botsteam-"+name, passphrase)
	} else {
		block, err = ssh.MarshalPrivateKey(private, "botsteam-"+name)
	}
	if err != nil {
		return ClientKey{}, err
	}
	pemData := pem.EncodeToMemory(block)
	defer clear(pemData)
	if err = atomicPrivateWrite(path, pemData); err != nil {
		return ClientKey{}, err
	}
	return LoadClientKey(path, passphrase)
}

// authorizeScript runs under `sh -c` (works whatever the login shell is). The
// key arrives on stdin, never argv. It creates ~/.ssh (0700) and the file
// (0600 via umask) only when missing, never rewrites or re-permissions existing
// entries, adds a separating newline if needed and is idempotent.
const authorizeScript = `umask 077
d="$HOME/.ssh"; f="$d/authorized_keys"
[ -n "$HOME" ] && [ -d "$HOME" ] || { echo "HOME unavailable" >&2; exit 2; }
[ -d "$d" ] || mkdir -m 700 "$d" || exit 3
IFS= read -r line || exit 4
case "$line" in "ssh-ed25519 "*) ;; *) echo "unexpected key" >&2; exit 5;; esac
if [ -f "$f" ] && grep -qxF -- "$line" "$f"; then echo present; exit 0; fi
if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then printf "\n" >> "$f" || exit 6; fi
printf "%s\n" "$line" >> "$f" || exit 7
echo added`

// InstallAuthorizedKey appends line to the remote account's authorized_keys
// over the ready, host-key-verified connection id.
func (m *Manager) InstallAuthorizedKey(ctx context.Context, id, line string) (string, error) {
	if !strings.HasPrefix(line, "ssh-ed25519 ") || strings.ContainsAny(line, "\r\n\x00'") || len(line) > 1024 {
		return "", errors.New("invalid authorized key line")
	}
	c, err := m.ready(id)
	if err != nil {
		return "", err
	}
	if c.profile.OS == "windows" {
		return "", fmt.Errorf("%w: passwordless setup supports POSIX hosts", ErrUnsupported)
	}
	c.mu.Lock()
	client := c.ssh
	c.mu.Unlock()
	if client == nil {
		return "", ErrOffline
	}
	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOffline, err)
	}
	defer session.Close()
	session.Stdin = strings.NewReader(line + "\n")
	// Separate buffers: the SSH session copies stdout and stderr concurrently.
	var stdout, stderr bytes.Buffer
	session.Stdout, session.Stderr = &stdout, &stderr
	done := make(chan error, 1)
	go func() { done <- session.Run("sh -c '" + authorizeScript + "'") }()
	select {
	case <-ctx.Done():
		session.Signal(ssh.SIGKILL)
		return "", ctx.Err()
	case err = <-done:
	}
	bound := func(b *bytes.Buffer) string {
		s := strings.TrimSpace(b.String())
		if len(s) > 512 {
			s = s[:512]
		}
		return s
	}
	result := bound(&stdout)
	if err != nil {
		return "", fmt.Errorf("adding the key to ~/.ssh/authorized_keys failed: %s", strings.TrimSpace(result+" "+bound(&stderr)))
	}
	if result != "added" && result != "present" {
		return "", fmt.Errorf("unexpected authorized_keys result: %s", strings.TrimSpace(result+" "+bound(&stderr)))
	}
	return result, nil
}

// VerifyKeyLogin proves a key-only login to p works. The host key must already
// be pinned; this never prompts or adds trust.
func (m *Manager) VerifyKeyLogin(ctx context.Context, p Profile, keyPath string, passphrase []byte) error {
	if err := checkPrivate(keyPath, false); err != nil {
		return err
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	var signer ssh.Signer
	if len(passphrase) > 0 {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
	} else {
		signer, err = ssh.ParsePrivateKey(data)
	}
	clear(data)
	if err != nil {
		return errors.New("client key is invalid")
	}
	target := net.JoinHostPort(p.Hostname, strconv.Itoa(p.Port))
	config := &ssh.ClientConfig{User: p.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, Timeout: 20 * time.Second,
		HostKeyCallback: func(_ string, addr net.Addr, key ssh.PublicKey) error {
			if _, certificate := key.(*ssh.Certificate); certificate {
				return fmt.Errorf("%w: host_certificates_not_supported", ErrUnsupported)
			}
			_, unknown, err := m.trust.Check(target, addr, key)
			if err != nil {
				return err
			}
			if unknown {
				return errors.New("host key is not pinned")
			}
			return nil
		}}
	dialCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	raw, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", target)
	if err != nil {
		return errors.New("SSH TCP connection failed")
	}
	stop := context.AfterFunc(dialCtx, func() { raw.Close() })
	conn, chans, reqs, err := ssh.NewClientConn(raw, target, config)
	stop()
	if err != nil {
		raw.Close()
		return fmt.Errorf("key-only login was refused by the host: %w", err)
	}
	return ssh.NewClient(conn, chans, reqs).Close()
}

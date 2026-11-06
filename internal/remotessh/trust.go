package remotessh

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var ErrHostKeyMismatch = errors.New("host key mismatch: independently verify and manage trust; connection blocked")
var ErrHostKeyRevoked = errors.New("host key revoked: connection blocked")

type TrustStore struct {
	mu          sync.Mutex
	path        string
	Initialized bool
}

func randomID() string {
	var b [24]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}

func createPrivateTemp(dir string) (*os.File, error) {
	for attempts := 0; attempts < 100; attempts++ {
		f, err := createPrivateFile(filepath.Join(dir, ".trust-"+randomID()))
		if !os.IsExist(err) {
			return f, err
		}
	}
	return nil, fmt.Errorf("create private temporary file: %w", os.ErrExist)
}

// OpenTrustStore only uses the application's explicit path. Missing files are
// initialized exclusively; unreadable/malformed/unsafe files are fatal.
func OpenTrustStore(path string) (*TrustStore, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("application trust file requires absolute path")
	}
	if err := checkPrivate(filepath.Dir(path), true); err != nil {
		return nil, err
	}
	s := &TrustStore{path: path}
	f, e := createPrivateFile(path)
	switch {
	case e == nil:
		if e = f.Close(); e != nil {
			return nil, e
		}
		s.Initialized = true
	case !os.IsExist(e):
		return nil, e
	}
	if e = checkPrivate(path, false); e != nil {
		return nil, e
	}
	if _, e = knownhosts.New(path); e != nil {
		return nil, fmt.Errorf("invalid application trust store: %w", e)
	}
	return s, nil
}
func (s *TrustStore) Check(target string, remote net.Addr, key ssh.PublicKey) (known []string, unknown bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(target, remote, key)
}
func (s *TrustStore) check(target string, remote net.Addr, key ssh.PublicKey) ([]string, bool, error) {
	if e := checkPrivate(s.path, false); e != nil {
		return nil, false, e
	}
	callback, e := knownhosts.New(s.path)
	if e != nil {
		return nil, false, e
	}
	e = callback(target, remote, key)
	if e == nil {
		return nil, false, nil
	}
	var revoked *knownhosts.RevokedError
	if errors.As(e, &revoked) {
		return nil, false, ErrHostKeyRevoked
	}
	var mismatch *knownhosts.KeyError
	if !errors.As(e, &mismatch) {
		return nil, false, e
	}
	if len(mismatch.Want) == 0 {
		return nil, true, nil
	}
	var known []string
	for _, w := range mismatch.Want {
		known = append(known, ssh.FingerprintSHA256(w.Key))
	}
	return known, false, ErrHostKeyMismatch
}
func (s *TrustStore) Accept(target string, remote net.Addr, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, unknown, e := s.check(target, remote, key)
	if e != nil {
		return e
	}
	if !unknown {
		return nil
	}
	data, e := os.ReadFile(s.path)
	if e != nil {
		return e
	}
	if len(data) > 1<<20 {
		return errors.New("trust store too large")
	}
	data = append(data, []byte("\n"+knownhosts.Line([]string{knownhosts.Normalize(target)}, key)+"\n")...)
	return atomicPrivateWrite(s.path, data)
}

// Fingerprints lists SHA256 fingerprints pinned for one host:port target. It
// only reads the application's own trust file.
func (s *TrustStore) Fingerprints(target string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := checkPrivate(s.path, false); e != nil {
		return nil, e
	}
	data, e := os.ReadFile(s.path)
	if e != nil {
		return nil, e
	}
	want := knownhosts.Normalize(target)
	var out []string
	for rest := data; len(rest) > 0; {
		marker, hosts, key, _, next, err := ssh.ParseKnownHosts(rest)
		if err != nil {
			break
		}
		rest = next
		if marker != "" {
			continue
		}
		for _, h := range hosts {
			if h == want {
				out = append(out, ssh.FingerprintSHA256(key))
				break
			}
		}
	}
	return out, nil
}

// KnownFingerprints returns the pinned host-key fingerprints for a profile.
func (m *Manager) KnownFingerprints(p Profile) ([]string, error) {
	return m.trust.Fingerprints(net.JoinHostPort(p.Hostname, strconv.Itoa(p.Port)))
}

func atomicPrivateWrite(path string, data []byte) error {
	if e := checkPrivate(filepath.Dir(path), true); e != nil {
		return e
	}
	f, e := createPrivateTemp(filepath.Dir(path))
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	if e = checkPrivate(name, false); e != nil {
		return e
	}
	return publishPrivateFile(name, path)
}

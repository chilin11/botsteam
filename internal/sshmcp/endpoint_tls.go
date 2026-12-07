package sshmcp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"botsteam/internal/safefile"
)

const endpointFile = "endpoint.json"

var errEndpoint = errors.New("private Run MCP endpoint unavailable or invalid")

type endpointDescriptor struct {
	Address    string
	Kind       string
	Server     [32]byte
	ClientDER  []byte
	ClientSeed []byte
}

func newCertificate() (tls.Certificate, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, pub, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// Each end pins exactly the peer's Run-specific public certificate. TLS proves
// possession of its private key before any MCP frame is accepted.
func verifyPeer(pin [32]byte) func([][]byte, [][]*x509.Certificate) error {
	return func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) != 1 || sha256.Sum256(raw[0]) != pin {
			return errEndpoint
		}
		return nil
	}
}

func listenPrivateTCP(kind string) (net.Listener, string, string, error) {
	server, err := newCertificate()
	if err != nil {
		return nil, "", "", err
	}
	client, err := newCertificate()
	if err != nil {
		return nil, "", "", err
	}
	dir, err := safefile.CreatePrivateDir(os.TempDir(), "botsteam-mcp-")
	if err != nil {
		return nil, "", "", err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = os.Remove(dir)
		return nil, "", "", err
	}
	path := filepath.Join(dir, endpointFile)
	d := endpointDescriptor{l.Addr().String(), kind, sha256.Sum256(server.Certificate[0]), client.Certificate[0], client.PrivateKey.(ed25519.PrivateKey).Seed()}
	raw, err := json.Marshal(d)
	if err == nil {
		err = safefile.WritePrivate(path, raw)
	}
	if err != nil {
		_ = l.Close()
		_ = os.RemoveAll(dir)
		return nil, "", "", err
	}
	return tls.NewListener(l, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{server}, ClientAuth: tls.RequireAnyClientCert, VerifyPeerCertificate: verifyPeer(sha256.Sum256(client.Certificate[0]))}), path, dir, nil
}

func readEndpoint(path, expected string) (endpointDescriptor, error) {
	var d endpointDescriptor
	if !filepath.IsAbs(path) || filepath.Base(path) != endpointFile || safefile.CheckPrivateDir(filepath.Dir(path)) != nil {
		return d, errEndpoint
	}
	st, err := os.Lstat(path)
	if err != nil || !safefile.PrivateRegular(path, st) {
		return d, errEndpoint
	}
	f, err := os.Open(path)
	if err != nil {
		return d, errEndpoint
	}
	defer f.Close()
	if fi, e := f.Stat(); e != nil || !os.SameFile(st, fi) {
		return d, errEndpoint
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &d) != nil || d.Kind != expected || len(d.ClientSeed) != ed25519.SeedSize || len(d.ClientDER) == 0 {
		return endpointDescriptor{}, errEndpoint
	}
	host, port, err := net.SplitHostPort(d.Address)
	n, e := strconv.Atoi(port)
	if err != nil || e != nil || host != "127.0.0.1" || n < 1 || n > 65535 {
		return endpointDescriptor{}, errEndpoint
	}
	return d, nil
}

func dialPrivateTCP(path, kind string) (net.Conn, error) {
	d, err := readEndpoint(path, kind)
	if err != nil {
		return nil, err
	}
	key := ed25519.NewKeyFromSeed(d.ClientSeed)
	// The self-signed server is authenticated exclusively by its private pin.
	dialer := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyPeerCertificate: verifyPeer(d.Server), Certificates: []tls.Certificate{{Certificate: [][]byte{d.ClientDER}, PrivateKey: key}}}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp4", d.Address)
	if err != nil {
		return nil, errEndpoint
	}
	return conn, nil
}

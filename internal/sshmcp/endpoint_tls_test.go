package sshmcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPrivateTCPEndpointAuthenticatesBothPeersAndRevokes(t *testing.T) {
	catalog := browserCatalog{}
	listener, path, dir, err := listenPrivateTCP(catalog.serverName())
	if err != nil {
		t.Fatal(err)
	}
	path, stop, err := runEndpoint(t.Context(), listener, path, dir, catalog, func(context.Context, string, json.RawMessage) (any, error) { return "bound", nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	desc, err := readEndpoint(path, catalog.serverName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readEndpoint(path, MemberServerName); err == nil {
		t.Fatal("wrong catalog")
	}
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	rogue, err := newCertificate()
	if err != nil {
		t.Fatal(err)
	}
	for _, certs := range [][]tls.Certificate{nil, {rogue}} {
		conn, e := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp4", desc.Address, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyPeerCertificate: verifyPeer(desc.Server), Certificates: certs})
		if e == nil {
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte(req))
			buf := make([]byte, 64)
			n, e := conn.Read(buf)
			conn.Close()
			if e == nil || n > 0 {
				t.Fatal("unauthenticated peer received MCP data")
			}
		}
	}
	conn, err := dialPrivateTCP(path, catalog.serverName())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	var out bytes.Buffer
	if err = relayConnected(conn, strings.NewReader(req), &out); err != nil || !strings.Contains(out.String(), `"name":"Browser"`) {
		t.Fatalf("bound relay: %v %s", err, out.String())
	}
	if err = verifyPeer(desc.Server)(rogue.Certificate, nil); err == nil {
		t.Fatal("accepted the wrong server certificate")
	}
	stop()
	stop()
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("descriptor survived Run: %v", err)
	}
	if conn, err = dialPrivateTCP(path, catalog.serverName()); err == nil {
		conn.Close()
		t.Fatal("revoked descriptor accepted")
	}
}

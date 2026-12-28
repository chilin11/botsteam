package main

import (
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestListenAddress(t *testing.T) {
	for input, want := range map[string]string{
		"8099": "0.0.0.0:8099", ":8099": "0.0.0.0:8099", "0.0.0.0:8099": "0.0.0.0:8099",
		"127.0.0.1:8099": "127.0.0.1:8099", "localhost:8099": "127.0.0.1:8099",
		"[::]:8099": "[::]:8099", "[::1]:8099": "[::1]:8099",
	} {
		got, err := listenAddress(input)
		if err != nil || got != want {
			t.Errorf("listenAddress(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"example.com:8099", "203.0.113.1:8099", "192.168.1.2:8099", "[broken"} {
		if _, err := listenAddress(input); err == nil {
			t.Errorf("unsafe/unsupported address admitted: %q", input)
		}
	}
}

func TestLocalBackendURL(t *testing.T) {
	for ip, want := range map[string]string{
		"0.0.0.0": "http://127.0.0.1:8099", "::": "http://[::1]:8099",
		"127.0.0.1": "http://127.0.0.1:8099", "::1": "http://[::1]:8099",
	} {
		if got := localBackendURL(&net.TCPAddr{IP: net.ParseIP(ip), Port: 8099}); got != want {
			t.Errorf("localBackendURL(%q) = %q; want %q", ip, got, want)
		}
	}
	listener, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	local, err := url.Parse(localBackendURL(listener.Addr().(*net.TCPAddr)))
	if err != nil {
		t.Fatal(err)
	}
	connection, err := net.DialTimeout("tcp", local.Host, time.Second)
	if err != nil {
		t.Fatalf("wildcard listener unreachable via private loopback URL: %v", err)
	}
	connection.Close()
}

func TestDesktopWildcardUsesExactPreviewOrigin(t *testing.T) {
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	bound := listener.Addr().(*net.TCPAddr)
	base := backendOrigin("0.0.0.0:0", bound)
	if got := backendOrigin("[::]:0", &net.TCPAddr{IP: net.IPv6unspecified, Port: 8099}); got != "http://[::1]:8099" {
		t.Fatal(got)
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("IPv4 desktop listener bound as %s; preview origin %s does not match the Electron guest", bound, base)
	}
	local, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", local.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

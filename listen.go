package main

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

func listenAddress(addr string) (string, error) {
	if !strings.Contains(addr, ":") {
		addr = "0.0.0.0:" + addr
	}
	if strings.HasPrefix(addr, ":") {
		addr = "0.0.0.0" + addr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid listen address: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || (!ip.IsLoopback() && !ip.IsUnspecified()) {
		return "", errors.New("listen address must be loopback or all interfaces (0.0.0.0 or ::)")
	}
	return net.JoinHostPort(host, port), nil
}

// A dual-stack listener may report [::] for a requested 0.0.0.0 bind.
// Keep the configured IPv4 origin used by the Electron guest, not an alias.
func backendOrigin(configured string, bound *net.TCPAddr) string {
	host, _, _ := net.SplitHostPort(configured)
	if host == "0.0.0.0" && bound.IP.IsUnspecified() {
		return localBackendURL(&net.TCPAddr{IP: net.IPv4zero, Port: bound.Port})
	}
	return localBackendURL(bound)
}

// Model runtime callbacks and browser startup always use loopback, never the
// wildcard/LAN address or the remotely authenticated public entry point.
func localBackendURL(address *net.TCPAddr) string {
	ip := address.IP
	if ip.IsUnspecified() {
		if ip.To4() != nil {
			ip = net.IPv4(127, 0, 0, 1)
		} else {
			ip = net.IPv6loopback
		}
	}
	return "http://" + net.JoinHostPort(ip.String(), fmt.Sprint(address.Port))
}

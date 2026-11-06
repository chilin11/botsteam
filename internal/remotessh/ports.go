package remotessh

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ListeningPort is one TCP port the remote host accepts on a loopback or
// wildcard address, i.e. one that a Browser forward to 127.0.0.1 can reach.
// Process is a best-effort name for sockets owned by the helper's own user.
type ListeningPort struct {
	Port    int    `json:"port"`
	Process string `json:"process,omitempty"`
}

// ErrPortsUnsupported is returned by hosts without Linux /proc/net/tcp.
var ErrPortsUnsupported = errors.New("listing listening ports is supported on Linux hosts only")

const maxListeningPorts = 64

// listListeningPorts reads /proc/net/tcp{,6} only; it never runs a command.
func listListeningPorts() ([]ListeningPort, error) {
	if runtime.GOOS != "linux" {
		return nil, ErrPortsUnsupported
	}
	inodes := map[string]int{}
	found := map[int]string{}
	any := false
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		any = true
		parseProcNetTCP(io.LimitReader(f, 16<<20), func(port int, inode string) {
			if _, ok := found[port]; !ok {
				found[port] = ""
			}
			if inode != "" && inode != "0" {
				inodes[inode] = port
			}
		})
		f.Close()
	}
	if !any {
		return nil, ErrPortsUnsupported
	}
	if len(inodes) > 0 {
		nameSocketOwners(inodes, found)
	}
	out := make([]ListeningPort, 0, len(found))
	for port, process := range found {
		out = append(out, ListeningPort{Port: port, Process: process})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	if len(out) > maxListeningPorts {
		out = out[:maxListeningPorts]
	}
	return out, nil
}

// parseProcNetTCP reports LISTEN (state 0A) sockets bound to loopback or a
// wildcard address. Addresses bound to one external interface are skipped
// because a forward to 127.0.0.1 cannot reach them.
func parseProcNetTCP(r io.Reader, emit func(port int, inode string)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	first := true
	for scanner.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		host, portHex, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil || port == 0 || !reachableListenAddress(host) {
			continue
		}
		emit(int(port), fields[9])
	}
}

// reachableListenAddress decodes the kernel's per-32-bit-word little-endian hex.
func reachableListenAddress(hexAddr string) bool {
	raw, err := hex.DecodeString(hexAddr)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return false
	}
	ip := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		ip[i], ip[i+1], ip[i+2], ip[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	allZero := func(b []byte) bool {
		for _, v := range b {
			if v != 0 {
				return false
			}
		}
		return true
	}
	if len(ip) == 4 {
		return ip[0] == 127 || allZero(ip)
	}
	if allZero(ip) || allZero(ip[:15]) && ip[15] == 1 { // :: or ::1
		return true
	}
	// IPv4-mapped ::ffff:a.b.c.d
	if allZero(ip[:10]) && ip[10] == 0xff && ip[11] == 0xff {
		return ip[12] == 127 || allZero(ip[12:])
	}
	return false
}

// nameSocketOwners maps socket inodes to process names by scanning only the
// /proc/<pid>/fd links this user may read. All limits keep it cheap.
func nameSocketOwners(inodes map[string]int, found map[int]string) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	scanned := 0
	for _, entry := range entries {
		pid := entry.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		if scanned++; scanned > 4096 {
			return
		}
		fds, err := os.ReadDir(filepath.Join("/proc", pid, "fd"))
		if err != nil {
			continue
		}
		for i, fd := range fds {
			if i >= 4096 {
				break
			}
			link, err := os.Readlink(filepath.Join("/proc", pid, "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(link, "socket:[") {
				continue
			}
			port, ok := inodes[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")]
			if !ok || found[port] != "" {
				continue
			}
			comm, err := os.ReadFile(filepath.Join("/proc", pid, "comm"))
			if err != nil {
				continue
			}
			name := strings.TrimSpace(string(comm))
			if len(name) > 32 {
				name = name[:32]
			}
			found[port] = name
		}
	}
}

// ListeningPorts asks the connected helper for reachable listening ports.
func (m *Manager) ListeningPorts(ctx context.Context, id string) ([]ListeningPort, error) {
	c, e := m.ready(id)
	if e != nil {
		return nil, e
	}
	var out []ListeningPort
	e = c.peer.call(ctx, "", "ports", struct{}{}, &out)
	if e != nil && e.Error() == "helper request kind forbidden" {
		return nil, ErrHelperOutdated
	}
	return out, e
}

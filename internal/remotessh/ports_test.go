package remotessh

import (
	"runtime"
	"strings"
	"testing"
)

func TestParseProcNetTCPKeepsOnlyForwardableListeners(t *testing.T) {
	// 127.0.0.1:5173 LISTEN, 0.0.0.0:3000 LISTEN, 192.168.1.5:8080 LISTEN (external only),
	// 127.0.0.1:9000 ESTABLISHED, plus IPv6 ::1:8000, :::4000, fe80::1:7000 and ::ffff:127.0.0.1:6006.
	tcp := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1 0 100 0 0 10 0
   1: 00000000:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 222 1 0 100 0 0 10 0
   2: 0501A8C0:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 333 1 0 100 0 0 10 0
   3: 0100007F:2328 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 444 1 0 100 0 0 10 0
`
	tcp6 := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:1F40 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 555 1 0 100 0 0 10 0
   1: 00000000000000000000000000000000:0FA0 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 666 1 0 100 0 0 10 0
   2: 000080FE000000000000000001000000:1B58 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 777 1 0 100 0 0 10 0
   3: 0000000000000000FFFF00000100007F:1776 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 888 1 0 100 0 0 10 0
`
	got := map[int]string{}
	for _, text := range []string{tcp, tcp6} {
		parseProcNetTCP(strings.NewReader(text), func(port int, inode string) { got[port] = inode })
	}
	want := map[int]string{5173: "111", 3000: "222", 8000: "555", 4000: "666", 6006: "888"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for port, inode := range want {
		if got[port] != inode {
			t.Fatalf("port %d: got %q want %q (all %v)", port, got[port], inode, got)
		}
	}
}

func TestListListeningPortsPlatformGate(t *testing.T) {
	ports, err := listListeningPorts()
	if runtime.GOOS != "linux" {
		if err != ErrPortsUnsupported {
			t.Fatalf("non-Linux hosts must report unsupported, got %v", err)
		}
		return
	}
	if err != nil || len(ports) > maxListeningPorts {
		t.Fatalf("linux listing: %v %d", err, len(ports))
	}
}

package remotessh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// forwardFixture is an in-process SSH server whose direct-tcpip handler always
// reaches one fake "remote" dev server, so the requested remote port can be any
// number (including one that is busy on this test machine).
type forwardFixture struct {
	manager   *Manager
	conn      *connection
	mu        sync.Mutex
	requested []string
}

func (f *forwardFixture) targets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requested...)
}

func newForwardFixture(t *testing.T) *forwardFixture {
	t.Helper()
	backend := httptestServer(t, "remote-dev-server")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	fx := &forwardFixture{}
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		_, chans, reqs, err := ssh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for ch := range chans {
			if ch.ChannelType() != "direct-tcpip" {
				ch.Reject(ssh.UnknownChannelType, "only direct-tcpip")
				continue
			}
			var target struct {
				Host     string
				Port     uint32
				OrigHost string
				OrigPort uint32
			}
			if ssh.Unmarshal(ch.ExtraData(), &target) != nil {
				ch.Reject(ssh.ConnectionFailed, "bad payload")
				continue
			}
			fx.mu.Lock()
			fx.requested = append(fx.requested, net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
			fx.mu.Unlock()
			channel, requests, err := ch.Accept()
			if err != nil {
				continue
			}
			go ssh.DiscardRequests(requests)
			go func() {
				defer channel.Close()
				dev, err := net.Dial("tcp", backend)
				if err != nil {
					return
				}
				defer dev.Close()
				go func() { _, _ = io.Copy(dev, channel) }()
				_, _ = io.Copy(channel, dev)
			}()
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{User: "test", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	fx.conn = &connection{ctx: ctx, cancel: cancel, ssh: client, peer: &peer{}, runs: map[string]*remoteTransport{}, forwards: map[string]*Forward{}, status: ConnectionStatus{ID: "conn", Stage: "ready", Epoch: 7}}
	fx.manager = &Manager{connections: map[string]*connection{"conn": fx.conn}}
	return fx
}

func httptestServer(t *testing.T, body string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return listener.Addr().String()
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	return port
}

func get(t *testing.T, port int) string {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return string(raw)
}

func waitClosed(t *testing.T, f *Forward) {
	t.Helper()
	select {
	case <-f.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("forward was not released")
	}
}

func TestForwardPrefersSameLocalPortAndReachesRemoteLoopback(t *testing.T) {
	fx := newForwardFixture(t)
	port := freePort(t)
	f, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", port)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.LocalPort != port || f.RemotePort != port || f.Epoch != 7 {
		t.Fatalf("forward = %+v, want same local port %d at epoch 7", f, port)
	}
	if got := get(t, f.LocalPort); got != "remote-dev-server" {
		t.Fatalf("body = %q", got)
	}
	if targets := fx.targets(); len(targets) != 1 || targets[0] != net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) {
		t.Fatalf("remote targets = %v, want only remote loopback", targets)
	}
}

func TestForwardNeverShadowsALocalService(t *testing.T) {
	fx := newForwardFixture(t)
	local := httptestServer(t, "mac-local-service")
	_, raw, _ := net.SplitHostPort(local)
	port, _ := strconv.Atoi(raw)
	f, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", port)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.LocalPort == port || f.RemotePort != port {
		t.Fatalf("forward = %+v, must use another local port", f)
	}
	if got := get(t, f.LocalPort); got != "remote-dev-server" {
		t.Fatalf("forward body = %q", got)
	}
	if got := get(t, port); got != "mac-local-service" {
		t.Fatalf("local service was shadowed: %q", got)
	}
}

func TestForwardReleasesOnCloseAndConnectionLoss(t *testing.T) {
	fx := newForwardFixture(t)
	first, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	waitClosed(t, first)
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(first.LocalPort), time.Second); err == nil {
		t.Fatal("closed forward still accepts connections")
	}
	// Only the passed lifetime or the connection may release a forward.
	second, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-second.Done():
		t.Fatal("forward closed without its lifetime ending")
	case <-time.After(100 * time.Millisecond):
	}
	fx.conn.cancel()
	waitClosed(t, second)
	deadline := time.Now().Add(3 * time.Second)
	for {
		fx.conn.mu.Lock()
		n := len(fx.conn.forwards)
		fx.conn.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d forwards still registered", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForwardRejectsReservedAndOffline(t *testing.T) {
	fx := newForwardFixture(t)
	for _, port := range []int{0, -1, 65536, 8099} {
		if _, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", port); err == nil {
			t.Fatalf("port %d accepted", port)
		}
	}
	if _, err := fx.manager.ForwardPort(context.Background(), "conn", "", "scope", 3000); err == nil {
		t.Fatal("missing project accepted")
	}
	fx.conn.mu.Lock()
	fx.conn.status.Stage = "lost"
	fx.conn.mu.Unlock()
	if _, err := fx.manager.ForwardPort(context.Background(), "conn", "proj", "scope", freePort(t)); err != ErrOffline {
		t.Fatalf("offline err = %v", err)
	}
}

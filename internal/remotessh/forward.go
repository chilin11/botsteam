package remotessh

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

type Forward struct {
	ID           string `json:"id"`
	AuthorityID  string `json:"authority_id"`
	ProjectID    string `json:"project_id"`
	BrowserScope string `json:"browser_scope"`
	Epoch        uint64 `json:"epoch"`
	RemotePort   int    `json:"remote_port"`
	LocalPort    int    `json:"local_port"`
	listener     net.Listener
	cancel       context.CancelFunc
	once         sync.Once
	done         chan struct{}
}

func (f *Forward) Close() error {
	var e error
	f.once.Do(func() { f.cancel(); e = f.listener.Close(); close(f.done) })
	return e
}

// Done is closed once the local listener is released (explicit close, parent
// context, connection loss or disconnect). A closed forward is never reused.
func (f *Forward) Done() <-chan struct{} { return f.done }

// localPortAnswers reports whether something on THIS machine already accepts
// the port on either loopback family. Go listeners set SO_REUSEADDR, so a
// specific 127.0.0.1 bind could otherwise shadow a local wildcard service.
func localPortAnswers(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, e := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond)
		if e == nil {
			conn.Close()
			return true
		}
	}
	return false
}

// listenLoopback prefers the remote port number locally so absolute redirects,
// CORS origins and HMR URLs keep working; it never takes over a local service
// and falls back to a random loopback port.
func listenLoopback(port int) (net.Listener, error) {
	if !localPortAnswers(port) {
		if listener, e := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); e == nil {
			return listener, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

// ForwardPort opens only local 127.0.0.1 -> SSH direct-tcpip remote 127.0.0.1.
// The parent must derive browserScope/projectID from trusted local identity.
// ctx must outlive the request that asked for it; the forward also closes with
// the connection. A listener is NOT a remote service health result.
func (m *Manager) ForwardPort(ctx context.Context, id, projectID, browserScope string, port int) (*Forward, error) {
	if port < 1 || port > 65535 || port == 8099 || projectID == "" || browserScope == "" {
		return nil, errors.New("invalid or reserved loopback forward")
	}
	c, e := m.ready(id)
	if e != nil {
		return nil, e
	}
	c.mu.Lock()
	full := len(c.forwards) >= 16
	c.mu.Unlock()
	if full {
		return nil, errors.New("port forward bound exceeded")
	}
	listener, e := listenLoopback(port)
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	f := &Forward{ID: randomID(), AuthorityID: id, ProjectID: projectID, BrowserScope: browserScope, RemotePort: port, LocalPort: listener.Addr().(*net.TCPAddr).Port, listener: listener, cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	if len(c.forwards) >= 16 || c.status.Stage != "ready" || c.ctx.Err() != nil {
		c.mu.Unlock()
		f.Close()
		return nil, errors.New("port forward unavailable: connection not ready or bound exceeded")
	}
	f.Epoch = c.status.Epoch
	c.forwards[f.ID] = f
	c.mu.Unlock()
	go func() {
		select {
		case <-life.Done():
		case <-c.ctx.Done():
		}
		f.Close()
	}()
	go func() {
		defer func() { c.mu.Lock(); delete(c.forwards, f.ID); c.mu.Unlock() }()
		sem := make(chan struct{}, 16)
		for {
			local, e := listener.Accept()
			if e != nil {
				return
			}
			select {
			case sem <- struct{}{}:
			default:
				local.Close()
				continue
			}
			go func() {
				defer func() { <-sem }()
				defer local.Close()
				dial, stop := context.WithTimeout(life, 10*time.Second)
				remote, e := c.ssh.DialContext(dial, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
				stop()
				if e != nil {
					return
				}
				defer remote.Close()
				closeBoth := func() { local.Close(); remote.Close() }
				stopAfter := context.AfterFunc(life, closeBoth)
				defer stopAfter()
				local.SetDeadline(time.Now().Add(30 * time.Minute))
				timer := time.AfterFunc(30*time.Minute, closeBoth)
				defer timer.Stop()
				done := make(chan struct{})
				go func() { _, _ = io.Copy(remote, io.LimitReader(local, 256<<20)); close(done); closeBoth() }()
				_, _ = io.Copy(local, io.LimitReader(remote, 256<<20))
				closeBoth()
				<-done
			}()
		}
	}()
	return f, nil
}

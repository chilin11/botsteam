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
}

func (f *Forward) Close() error {
	var e error
	f.once.Do(func() { f.cancel(); e = f.listener.Close() })
	return e
}

// ForwardPort opens only local 127.0.0.1 -> SSH direct-tcpip remote 127.0.0.1.
// The parent must derive browserScope/projectID from trusted local identity and
// enforce navigation scope. A listener is NOT a remote service health result.
func (m *Manager) ForwardPort(ctx context.Context, id, projectID, browserScope string, port int) (*Forward, error) {
	if port < 1 || port > 65535 || port == 8099 || projectID == "" || browserScope == "" {
		return nil, errors.New("invalid or reserved loopback forward")
	}
	c, e := m.ready(id)
	if e != nil {
		return nil, e
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	f := &Forward{ID: randomID(), AuthorityID: id, ProjectID: projectID, BrowserScope: browserScope, Epoch: c.status.Epoch, RemotePort: port, LocalPort: listener.Addr().(*net.TCPAddr).Port, listener: listener, cancel: cancel}
	c.mu.Lock()
	if len(c.forwards) >= 16 {
		c.mu.Unlock()
		f.Close()
		return nil, errors.New("port forward bound exceeded")
	}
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

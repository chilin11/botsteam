// Package sshmcp exposes a Run-bound tool callback over a private Unix socket.
// The caller owns authorization (including shell and sudo), CAS, workspace
// identity, filesystem confinement, recursive search filtering, and SSH.
package sshmcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// Worst-case JSON escaping for a native 512 KiB file plus the envelope.
	maxRequest  = 6*maxFileBytes + (64 << 10)
	maxResponse = 8 << 20
	maxClients  = 8
	callTimeout = 2 * time.Minute // read-only tools only; covers an SSH rebind
)

// Host starts one endpoint per invocation. allow is the Run's frozen tool
// groups. call must honor context cancellation; close is idempotent and joins
// all callbacks before returning.
func Host(ctx context.Context, allow Allow, call func(context.Context, string, json.RawMessage) (any, error)) (socketPath string, close func(), err error) {
	return startHost(ctx, allow, call)
}

// CoordinatorHost has an independent catalog and endpoint. A coordinator socket
// cannot call workspace tools, nor can an SSH socket call coordination tools.
func CoordinatorHost(ctx context.Context, call func(context.Context, string, json.RawMessage) (any, error)) (string, func(), error) {
	return startHost(ctx, coordinatorCatalog{}, call)
}

// MemberHost serves the fixed member catalog over the same private transport.
func MemberHost(ctx context.Context, call func(context.Context, string, json.RawMessage) (any, error)) (string, func(), error) {
	return MemberHostWithMode(ctx, false, call)
}

// MemberHostWithMode freezes discovery and dispatch to the same per-Run catalog.
func MemberHostWithMode(ctx context.Context, readOnly bool, call func(context.Context, string, json.RawMessage) (any, error)) (string, func(), error) {
	return startHost(ctx, coordinatorCatalog{member: true, readOnly: readOnly}, call)
}

func startHost(ctx context.Context, catalog toolCatalog, call toolCall) (socketPath string, close func(), err error) {
	if ctx == nil || call == nil {
		return "", nil, errors.New("missing SSH MCP context or callback")
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if runtime.GOOS == "windows" {
		listener, path, dir, err := listenPrivateTCP(catalog.serverName())
		if err != nil {
			return "", nil, err
		}
		return runEndpoint(ctx, listener, path, dir, catalog, call)
	}
	// macOS TMPDIR can exceed sockaddr_un.sun_path by itself. MkdirTemp's
	// exclusive, mode-0700 directory protects the socket even before chmod.
	dir, err := os.MkdirTemp("/tmp", "bt-mcp-")
	if err != nil {
		return "", nil, err
	}
	socketPath = filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		os.Remove(dir)
		return "", nil, err
	}
	if err = os.Chmod(socketPath, 0600); err != nil {
		listener.Close()
		os.Remove(dir)
		return "", nil, err
	}
	return runEndpoint(ctx, listener, socketPath, dir, catalog, call)
}

func runEndpoint(ctx context.Context, listener net.Listener, socketPath, dir string, catalog toolCatalog, call toolCall) (string, func(), error) {
	life, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go runHost(life, cancel, listener, dir, catalog, call, done)
	return socketPath, func() { cancel(); <-done }, nil
}

func runHost(ctx context.Context, cancel context.CancelFunc, l net.Listener, dir string, catalog toolCatalog, call toolCall, done chan struct{}) {
	defer close(done)
	defer os.RemoveAll(dir)
	stop := make(chan struct{})
	go func() { <-ctx.Done(); l.Close(); close(stop) }()
	var clients sync.WaitGroup
	slots := make(chan struct{}, maxClients)
	for {
		conn, err := l.Accept()
		if err != nil {
			break
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		clients.Add(1)
		go func() {
			defer clients.Done()
			defer func() { <-slots }()
			if peer, ok := conn.(*tls.Conn); ok {
				auth, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := peer.HandshakeContext(auth)
				cancel()
				if err != nil {
					conn.Close()
					return
				}
			}
			serve(ctx, conn, catalog, call)
		}()
	}
	cancel()
	<-stop
	clients.Wait()
}

func scanner(reader io.Reader, limit int) *bufio.Scanner {
	s := bufio.NewScanner(reader)
	s.Buffer(make([]byte, 4096), limit+1)
	return s
}

func serve(parent context.Context, conn net.Conn, catalog toolCatalog, call toolCall) {
	ctx, cancel := context.WithCancel(parent)
	// Register queued calls before reading the next frame, so cancellation
	// cannot race ahead of the callback acquiring its context.
	type frame struct {
		data   []byte
		ctx    context.Context
		cancel context.CancelFunc
		key    string
	}
	var mu sync.Mutex
	pending := map[string]context.CancelFunc{}
	frames := make(chan frame, 2)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer cancel()
		s := scanner(conn, maxRequest)
		for s.Scan() {
			f := frame{data: append([]byte(nil), s.Bytes()...), ctx: ctx}
			req, ok := objectFields(f.data, "jsonrpc", "id", "method", "params")
			if ok && utf8.Valid(f.data) && text(req["jsonrpc"]) == "2.0" {
				method, id := text(req["method"]), req["id"]
				if id == nil && method != "" {
					if method == "notifications/cancelled" {
						params, ok := objectFields(req["params"], "requestId", "reason", "_meta")
						if target := params["requestId"]; ok && target != nil && validID(target) {
							mu.Lock()
							if stop := pending[idKey(target)]; stop != nil {
								stop()
							}
							mu.Unlock()
						}
					}
					continue // notifications never execute tools or get a reply
				}
				if method == "tools/call" && id != nil && validID(id) {
					key := idKey(id)
					mu.Lock()
					if pending[key] == nil {
						f.ctx, f.cancel = context.WithCancel(ctx)
						f.key, pending[key] = key, f.cancel
					}
					mu.Unlock()
				}
			}
			select {
			case frames <- f:
			default:
				return
			}
		}
	}()
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() { conn.Close(); close(closed) })
	defer func() { cancel(); <-closed; <-readDone }()
	seen := make(requestIDs)
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-frames:
			if ctx.Err() != nil {
				return
			}
			response := seen.dispatch(frame.ctx, frame.data, catalog, call)
			if frame.cancel != nil {
				mu.Lock()
				delete(pending, frame.key)
				frame.cancel()
				mu.Unlock()
			}
			if response == nil {
				continue
			}
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := conn.Write(append(response, '\n')); err != nil {
				return
			}
		}
	}
}

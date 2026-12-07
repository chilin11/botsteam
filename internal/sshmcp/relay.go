package sshmcp

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"

	"botsteam/internal/safefile"
	"time"
	"unicode/utf8"
)

// A closed MCP pipe/socket means its client is gone. A file or in-memory
// transcript has no client lifetime: EOF there must drain the final reply.
func liveInput(r io.Reader) bool {
	switch v := r.(type) {
	case *os.File:
		st, err := v.Stat()
		return err != nil || !st.Mode().IsRegular()
	case *io.PipeReader, net.Conn:
		return true
	}
	return false
}

// Relay connects stdin/stdout to exactly one local Host, without retrying.
// Both directions must stay live while a mutation is waiting for approval.
func Relay(socketPath string, input io.Reader, output io.Writer) error {
	return RelayEndpoint(socketPath, "", input, output)
}

// ValidateEndpoint rejects the wrong endpoint type before launching a relay.
func ValidateEndpoint(path, kind string) error {
	if runtime.GOOS == "windows" {
		_, err := readEndpoint(path, kind)
		return err
	}
	st, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 || safefile.CheckPrivateDir(filepath.Dir(path)) != nil {
		return errEndpoint
	}
	return nil
}

func RelayEndpoint(path, kind string, input io.Reader, output io.Writer) error {
	if input == nil || output == nil {
		return errors.New("MCP relay requires stdio")
	}
	if err := ValidateEndpoint(path, kind); err != nil {
		return err
	}
	var conn net.Conn
	var err error
	if runtime.GOOS == "windows" {
		conn, err = dialPrivateTCP(path, kind)
	} else {
		conn, err = net.DialTimeout("unix", path, 3*time.Second)
	}
	if err != nil {
		return err
	}
	return relayConnected(conn, input, output)
}

func relayConnected(conn net.Conn, input io.Reader, output io.Writer) error {
	live := liveInput(input)
	// A finite batch may contain many requests. Limit outstanding replies to
	// the host queue size. A live pipe must keep reading even when full, so
	// that cancellations and disconnects can't be stuck behind an approval.
	credits := make(chan struct{}, 2)
	for i := 0; i < cap(credits); i++ {
		credits <- struct{}{}
	}
	finished := make(chan struct{})
	closing := make(chan struct{})
	var peerErr error
	go func() {
		defer close(finished)
		s := scanner(conn, maxResponse)
		for s.Scan() {
			line := append(s.Bytes(), '\n')
			n, err := output.Write(line)
			if err != nil {
				peerErr = err
				break
			}
			if n != len(line) {
				peerErr = io.ErrShortWrite
				break
			}
			if !live {
				select {
				case credits <- struct{}{}:
				case <-closing:
					return
				}
			}
		}
		if peerErr == nil {
			peerErr = s.Err()
		}
		if peerErr == nil {
			peerErr = io.ErrUnexpectedEOF
		}
		conn.Close()
		select {
		case <-closing:
		default:
			if c, ok := input.(io.ReadCloser); ok {
				c.Close()
			}
		}
	}()
	defer func() { close(closing); conn.Close(); <-finished }()
	s := scanner(input, maxRequest)
	for s.Scan() {
		line := s.Bytes()
		if !live {
			req, ok := objectFields(line, "jsonrpc", "method", "id", "params")
			notify := ok && utf8.Valid(line) && text(req["jsonrpc"]) == "2.0" && text(req["method"]) != "" && req["id"] == nil
			if !notify {
				select {
				case <-credits:
				case <-finished:
					return peerErr
				}
			}
		}
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Write(append(bytes.Clone(line), '\n')); err != nil {
			return err
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if !live {
		// All credits are returned only after the last output.Write completes.
		for i := 0; i < cap(credits); i++ {
			select {
			case <-credits:
			case <-finished:
				return peerErr
			}
		}
	}
	return nil
}

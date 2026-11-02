package remotessh

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const ProtocolMajor = 1
const maxFrameBytes = 2 * 1024 * 1024
const wireMagic = "BOTSTEAM-REMOTE/1\n"

type frame struct {
	V     int             `json:"v"`
	Epoch uint64          `json:"epoch"`
	Run   string          `json:"run,omitempty"`
	ID    string          `json:"id"`
	Kind  string          `json:"kind"`
	Body  json.RawMessage `json:"body,omitempty"`
	Reply bool            `json:"reply,omitempty"`
	Error string          `json:"error,omitempty"`
}

func readFrame(r io.Reader) (frame, error) {
	var f frame
	var head [4]byte
	if _, e := io.ReadFull(r, head[:]); e != nil {
		return f, e
	}
	size := binary.BigEndian.Uint32(head[:])
	if size == 0 || size > maxFrameBytes {
		return f, errors.New("remote frame size exceeded")
	}
	b := make([]byte, int(size))
	if _, e := io.ReadFull(r, b); e != nil {
		return f, e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e := d.Decode(&f); e != nil {
		return f, e
	}
	if d.Decode(new(any)) != io.EOF || f.V != ProtocolMajor || f.ID == "" || len(f.ID) > 128 || len(f.Kind) > 64 || len(f.Run) > 128 {
		return f, errors.New("invalid remote frame envelope")
	}
	return f, nil
}
func writeFrame(w io.Writer, f frame) error {
	b, e := json.Marshal(f)
	if e != nil {
		return e
	}
	if len(b) == 0 || len(b) > maxFrameBytes {
		return errors.New("remote frame size exceeded")
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(b)))
	if _, e = io.Copy(w, bytes.NewReader(head[:])); e != nil {
		return e
	}
	_, e = io.Copy(w, bytes.NewReader(b))
	return e
}
func exchangeMagic(r io.Reader, w io.Writer, client bool) error {
	read := func() error {
		b := make([]byte, len(wireMagic))
		_, e := io.ReadFull(r, b)
		if e != nil {
			return e
		}
		if string(b) != wireMagic {
			return errors.New("remote protocol magic mismatch (login banner or incompatible helper)")
		}
		return nil
	}
	write := func() error { _, e := io.WriteString(w, wireMagic); return e }
	if client {
		if e := write(); e != nil {
			return e
		}
		return read()
	}
	if e := read(); e != nil {
		return e
	}
	return write()
}

type writeRequest struct {
	f    frame
	done chan error
}
type seenRequest struct {
	hash     string
	done     chan struct{}
	response frame
}
type peer struct {
	ctx       context.Context
	cancel    context.CancelFunc
	epoch     uint64
	reader    io.Reader
	writer    io.Writer
	closeWire func()
	handler   func(context.Context, frame) (json.RawMessage, error)
	event     func(frame) error
	mu        sync.Mutex
	pending   map[string]chan frame
	seen      map[string]*seenRequest
	err       error
	writes    chan writeRequest
	workers   chan struct{}
	done      chan struct{}
	once      sync.Once
}

func newPeer(ctx context.Context, r io.Reader, w io.Writer, epoch uint64, closeWire func(), handler func(context.Context, frame) (json.RawMessage, error), event func(frame) error) *peer {
	ctx, cancel := context.WithCancel(ctx)
	p := &peer{ctx: ctx, cancel: cancel, epoch: epoch, reader: r, writer: w, closeWire: closeWire, handler: handler, event: event, pending: map[string]chan frame{}, seen: map[string]*seenRequest{}, writes: make(chan writeRequest, 64), workers: make(chan struct{}, 16), done: make(chan struct{})}
	go p.writeLoop()
	go p.readLoop()
	return p
}
func (p *peer) fail(e error) {
	p.once.Do(func() {
		p.mu.Lock()
		p.err = e
		p.mu.Unlock()
		p.cancel()
		if p.closeWire != nil {
			p.closeWire()
		}
		close(p.done)
	})
}
func (p *peer) writeLoop() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case req := <-p.writes:
			e := writeFrame(p.writer, req.f)
			req.done <- e
			if e != nil {
				p.fail(e)
				return
			}
		}
	}
}
func (p *peer) send(ctx context.Context, f frame) error {
	f.V = ProtocolMajor
	f.Epoch = p.epoch
	if f.ID == "" {
		f.ID = randomID()
	}
	req := writeRequest{f: f, done: make(chan error, 1)}
	select {
	case <-p.ctx.Done():
		return ErrOffline
	case <-ctx.Done():
		return ctx.Err()
	case p.writes <- req:
	}
	select {
	case <-p.ctx.Done():
		return ErrOffline
	case <-ctx.Done():
		p.fail(ctx.Err())
		return ctx.Err()
	case e := <-req.done:
		return e
	}
}
func (p *peer) call(ctx context.Context, run, kind string, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, e := json.Marshal(body)
	if e != nil {
		return e
	}
	id := randomID()
	reply := make(chan frame, 1)
	p.mu.Lock()
	if len(p.pending) >= 64 {
		p.mu.Unlock()
		return errors.New("remote concurrent request limit")
	}
	p.pending[id] = reply
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	if e = p.send(ctx, frame{ID: id, Run: run, Kind: kind, Body: raw}); e != nil {
		return e
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("remote request uncertain; not replayed: %w", ctx.Err())
	case <-p.ctx.Done():
		return ErrOffline
	case f := <-reply:
		if f.Kind != kind || f.Run != run {
			return errors.New("remote response identity mismatch")
		}
		if f.Error != "" {
			return remoteError(f.Error)
		}
		if out != nil {
			return json.Unmarshal(f.Body, out)
		}
		return nil
	}
}
func remoteError(s string) error {
	for _, e := range []error{ErrConflict, ErrVersionRequired, ErrEscape, ErrCleanupUnknown, ErrUnsupported, ErrNotStarted, ErrOffline, ErrNotFound, ErrPermission} {
		if s == e.Error() {
			return e
		}
		if strings.HasPrefix(s, e.Error()+": ") {
			return fmt.Errorf("%w: %s", e, strings.TrimPrefix(s, e.Error()+": "))
		}
	}
	return errors.New(s)
}
func (p *peer) readLoop() {
	for {
		f, e := readFrame(p.reader)
		if e != nil {
			p.fail(e)
			return
		}
		if f.Epoch != p.epoch {
			p.fail(errors.New("stale connection epoch"))
			return
		}
		if f.Reply {
			p.mu.Lock()
			ch := p.pending[f.ID]
			p.mu.Unlock()
			if ch != nil {
				ch <- f
			}
			continue
		}
		if f.Kind == "rpc_event" || f.Kind == "cleanup_receipt" {
			if p.event == nil {
				p.fail(errors.New("unexpected remote event"))
				return
			}
			if e = p.event(f); e != nil {
				p.fail(e)
				return
			}
			continue
		}
		hash := digest(append([]byte(f.Kind+"\x00"+f.Run+"\x00"), f.Body...))
		p.mu.Lock()
		old := p.seen[f.ID]
		if old == nil && len(p.seen) >= 4096 {
			p.mu.Unlock()
			p.fail(errors.New("remote request deduplication bound exceeded"))
			return
		}
		if old == nil {
			old = &seenRequest{hash: hash, done: make(chan struct{})}
			p.seen[f.ID] = old
		}
		p.mu.Unlock()
		if old.hash != hash {
			p.fail(errors.New("remote request ID reused with different body"))
			return
		}
		select {
		case p.workers <- struct{}{}:
		default:
			p.fail(errors.New("remote callback concurrency exceeded"))
			return
		}
		go func(f frame, s *seenRequest) {
			defer func() { <-p.workers }()
			// Each incoming ID is executed only once. Duplicate cached requests are
			// rejected rather than replaying side effects or authorizations.
			p.mu.Lock()
			executing := s.response.ID != ""
			if !executing {
				s.response = frame{ID: f.ID}
			}
			p.mu.Unlock()
			if executing {
				select {
				case <-s.done:
				case <-p.ctx.Done():
					return
				}
				_ = p.send(p.ctx, s.response)
				return
			}
			ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
			defer cancel()
			response := frame{ID: f.ID, Run: f.Run, Kind: f.Kind, Reply: true}
			if p.handler == nil {
				response.Error = "remote request kind not permitted"
			} else {
				b, e := p.handler(ctx, f)
				response.Body = b
				if e != nil {
					response.Error = e.Error()
					if len(response.Error) > 512 {
						response.Error = response.Error[:512]
					}
				}
			}
			p.mu.Lock()
			s.response = response
			p.mu.Unlock()
			close(s.done)
			_ = p.send(ctx, response)
		}(f, old)
	}
}

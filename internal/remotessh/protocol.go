package remotessh

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// v2 requires ordered request IDs, allowing bounded replay protection without
// imposing a request-count lifetime on the shared SSH connection.
const ProtocolMajor = 2
const maxFrameBytes = 2 * 1024 * 1024
const wireMagic = "BOTSTEAM-REMOTE/2\n"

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
	ctx  context.Context
	f    frame
	done chan error
}
type peer struct {
	ctx          context.Context
	cancel       context.CancelFunc
	epoch        uint64
	reader       io.Reader
	writer       io.Writer
	closeWire    func()
	handler      func(context.Context, frame) (json.RawMessage, error)
	event        func(frame) error
	mu           sync.Mutex
	pending      map[string]chan frame
	nextOutgoing uint64
	lastIncoming uint64
	lastReceived time.Time
	err          error
	writes       chan writeRequest
	workers      chan struct{}
	done         chan struct{}
	once         sync.Once
}

func newPeer(ctx context.Context, r io.Reader, w io.Writer, epoch uint64, closeWire func(), handler func(context.Context, frame) (json.RawMessage, error), event func(frame) error) *peer {
	ctx, cancel := context.WithCancel(ctx)
	p := &peer{ctx: ctx, cancel: cancel, epoch: epoch, reader: r, writer: w, closeWire: closeWire, handler: handler, event: event, pending: map[string]chan frame{}, lastReceived: time.Now(), writes: make(chan writeRequest, 64), workers: make(chan struct{}, 16), done: make(chan struct{})}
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

// Connection health follows received traffic, not any one model/tool request.
func (p *peer) responsiveWithin(window time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Since(p.lastReceived) < window
}

// Safe classifications only: never expose wire errors that may contain data.
func (p *peer) failureCode() string {
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "helper_request_timeout"
	case errors.Is(err, context.Canceled):
		return "helper_request_cancelled"
	default:
		return "transport_or_helper_closed"
	}
}
func (p *peer) writeLoop() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case req := <-p.writes:
			// Skip a queued call whose owner has ended. Once a frame starts, finish
			// writing it without using the caller's lifetime to close shared SSH.
			if err := req.ctx.Err(); err != nil {
				req.done <- err
				continue
			}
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
	// A finished caller must never enqueue work or poison a shared connection.
	if err := ctx.Err(); err != nil {
		return err
	}
	f.V = ProtocolMajor
	f.Epoch = p.epoch
	if f.ID == "" {
		f.ID = randomID()
	}
	req := writeRequest{ctx: ctx, f: f, done: make(chan error, 1)}
	select {
	case <-p.ctx.Done():
		return ErrOffline
	case <-ctx.Done():
		return ctx.Err()
	case p.writes <- req:
	}
	return p.awaitWrite(ctx, req)
}

func (p *peer) awaitWrite(ctx context.Context, req writeRequest) error {
	select {
	case <-p.ctx.Done():
		return ErrOffline
	case <-ctx.Done():
		// It may already be on the wire. Never retry or tear down another Run's
		// transport; the Run's own fenced cleanup handles uncertain side effects.
		return fmt.Errorf("remote request uncertain; not replayed: %w", ctx.Err())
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
	if err := ctx.Err(); err != nil {
		return err
	}
	reply := make(chan frame, 1)
	p.mu.Lock()
	if len(p.pending) >= 64 {
		p.mu.Unlock()
		return errors.New("remote concurrent request limit")
	}
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return err
	}
	// Allocate the ID and enqueue under one lock, so calls from different Runs
	// reach the wire in increasing order (cancelled queued calls may leave gaps).
	p.nextOutgoing++
	id := strconv.FormatUint(p.nextOutgoing, 10)
	p.pending[id] = reply
	req := writeRequest{ctx: ctx, f: frame{V: ProtocolMajor, Epoch: p.epoch, ID: id, Run: run, Kind: kind, Body: raw}, done: make(chan error, 1)}
	select {
	case p.writes <- req:
		p.mu.Unlock()
	default:
		delete(p.pending, id)
		p.mu.Unlock()
		return errors.New("remote write queue busy; request not sent")
	}
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	if e = p.awaitWrite(ctx, req); e != nil {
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
		p.mu.Lock()
		p.lastReceived = time.Now()
		p.mu.Unlock()
		if f.Reply {
			p.mu.Lock()
			ch := p.pending[f.ID]
			p.mu.Unlock()
			if ch != nil {
				select {
				case ch <- f:
				default:
				} // duplicate replies cannot stall shared I/O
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
		seq, err := strconv.ParseUint(f.ID, 10, 64)
		if err != nil || seq == 0 || strconv.FormatUint(seq, 10) != f.ID {
			p.fail(errors.New("invalid ordered remote request ID"))
			return
		}
		// Only the receive position is retained, not a lifetime history/cache.
		// Since requests are admitted in wire order, any old ID is a duplicate:
		// reject it without executing it again or dropping the shared transport.
		if seq <= p.lastIncoming {
			p.queueResponse(frame{ID: f.ID, Run: f.Run, Kind: f.Kind, Reply: true, Error: "remote request already received; not replayed"})
			continue
		}
		p.lastIncoming = seq
		if f.Kind == "heartbeat" {
			// Heartbeats are bounded, synchronous observations, independent of
			// task worker saturation. They never perform model/file/Shell work.
			p.queueResponse(p.handleRequest(f))
			continue
		}
		select {
		case p.workers <- struct{}{}:
			go func(f frame) {
				defer func() { <-p.workers }()
				response := p.handleRequest(f)
				ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
				defer cancel()
				_ = p.send(ctx, response)
			}(f)
		default:
			response := frame{ID: f.ID, Run: f.Run, Kind: f.Kind, Reply: true, Error: "remote callback busy; request not executed"}
			p.queueResponse(response)
		}
	}
}

// A bounded response queue applies backpressure to the request, not connection
// lifetime. A full queue can time out that request; it never replays a mutation.
func (p *peer) queueResponse(f frame) {
	f.V, f.Epoch = ProtocolMajor, p.epoch
	select {
	case p.writes <- writeRequest{ctx: p.ctx, f: f, done: make(chan error, 1)}:
	default:
	}
}

func (p *peer) handleRequest(f frame) frame {
	ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
	defer cancel()
	response := frame{ID: f.ID, Run: f.Run, Kind: f.Kind, Reply: true}
	if p.handler == nil {
		response.Error = "remote request kind not permitted"
	} else {
		b, err := p.handler(ctx, f)
		response.Body = b
		if err != nil {
			response.Error = err.Error()
			if len(response.Error) > 512 {
				response.Error = response.Error[:512]
			}
		}
	}
	return response
}

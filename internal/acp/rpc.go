package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const maxLineBytes = 32 << 20

// RPCError is a JSON-RPC error returned by the agent.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message) }

type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	callErr error           // normalized local result, never on wire
}

// Handler answers agent→client requests (id set) and notifications (id nil).
type Handler func(method string, params json.RawMessage, reply func(result any, err *RPCError))

// conn is one JSON-RPC 2.0 peer over newline-delimited stdio.
type conn struct {
	manager *Manager
	w       io.Writer
	wmu     sync.Mutex
	mu      sync.Mutex
	seq     int64
	pending map[string]chan wireMessage
	replied map[string]func(wireMessage) // run on the read loop, in wire order, before the caller wakes
	handler Handler
	done    chan struct{}
	err     error
}

func (manager *Manager) newConn(r io.Reader, w io.Writer, h Handler) *conn {
	if h == nil {
		// Logout and probes pass no handler; agy may still notify or ask.
		h = func(_ string, _ json.RawMessage, reply func(any, *RPCError)) {
			reply(nil, &RPCError{Code: -32601, Message: "method not supported"})
		}
	}
	c := &conn{manager: manager, w: w, pending: map[string]chan wireMessage{}, handler: h, done: make(chan struct{})}
	go c.read(r)
	return c
}

func (c *conn) read(r io.Reader) {
	defer close(c.done)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue // agy may print non-protocol lines (e.g. sign-in hints)
		}
		var m wireMessage
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			id := append(json.RawMessage(nil), m.ID...)
			go c.handler(m.Method, m.Params, func(result any, rerr *RPCError) { c.respond(id, result, rerr) })
		case m.Method != "":
			c.handler(m.Method, m.Params, func(any, *RPCError) {}) // ordered notifications
		default:
			c.mu.Lock()
			ch := c.pending[string(m.ID)]
			hook := c.replied[string(m.ID)]
			delete(c.pending, string(m.ID))
			delete(c.replied, string(m.ID))
			c.mu.Unlock()
			if ch != nil {
				if m.Error != nil && tosRPC(m.Error) {
					m.callErr = c.manager.suspend()
				}
				if hook != nil {
					hook(m)
				}
				ch <- m
			}
		}
	}
	c.mu.Lock()
	c.err = sc.Err()
	if c.err == nil {
		c.err = io.EOF
	}
	c.mu.Unlock()
}

func (c *conn) write(m wireMessage) error {
	m.JSONRPC = "2.0"
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(raw, '\n'))
	return err
}

func (c *conn) respond(id json.RawMessage, result any, rerr *RPCError) {
	m := wireMessage{ID: id, Error: rerr}
	if rerr == nil {
		raw, err := json.Marshal(result)
		if err != nil {
			raw = []byte("null")
		}
		m.Result = raw
	}
	_ = c.write(m)
}

func (c *conn) Notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(wireMessage{Method: method, Params: raw})
}

// errSuspendWoken is ErrSuspended for a request still pending in agy when
// another Run recorded the suspension; the caller must cancel that turn.
var errSuspendWoken = errors.Join(ErrSuspended)

// Call sends a request and waits for its result. A ToS suspension recorded by
// any Run sharing this Manager wakes the call immediately with ErrSuspended.
func (c *conn) Call(ctx context.Context, method string, params any, out any) error {
	return c.call(ctx, method, params, out, nil, nil)
}

// callWritten is Call that reports once the request is on the wire (or failed
// before it), so callers can order concurrent prompts without awaiting replies.
// replied (optional) runs on the read loop when the reply arrives, ordered
// with the session/update notifications around it; it must not block.
func (c *conn) callWritten(ctx context.Context, method string, params any, out any, written func(), replied func(wireMessage)) error {
	var once sync.Once
	release := func() {
		if written != nil {
			once.Do(written)
		}
	}
	defer release()
	return c.call(ctx, method, params, out, release, replied)
}

func (c *conn) call(ctx context.Context, method string, params any, out any, written func(), replied func(wireMessage)) error {
	suspended := c.manager.suspendSignal() // before the check: a later mark must close this channel
	if c.manager.suspension() != nil {
		return ErrSuspended
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.seq++
	id := json.RawMessage(fmt.Sprint(c.seq))
	ch := make(chan wireMessage, 1)
	c.pending[string(id)] = ch
	if replied != nil {
		if c.replied == nil {
			c.replied = map[string]func(wireMessage){}
		}
		c.replied[string(id)] = replied
	}
	c.mu.Unlock()
	if err = c.write(wireMessage{ID: id, Method: method, Params: raw}); err != nil {
		c.forget(id)
		return err
	}
	if written != nil {
		written()
	}
	result := func(m wireMessage) error {
		if m.callErr != nil {
			return m.callErr
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	}
	select {
	case m := <-ch:
		return result(m)
	case <-c.done:
		// read may have claimed the reply just before EOF or cancellation.
		if !c.forget(id) {
			return result(<-ch)
		}
		return errors.New("Antigravity ACP process exited")
	case <-ctx.Done():
		if !c.forget(id) {
			return result(<-ch)
		}
		return ctx.Err()
	case <-suspended:
		if !c.forget(id) {
			return result(<-ch)
		}
		return errSuspendWoken
	}
}

func (c *conn) forget(id json.RawMessage) bool {
	c.mu.Lock()
	_, pending := c.pending[string(id)]
	delete(c.pending, string(id))
	delete(c.replied, string(id))
	c.mu.Unlock()
	return pending
}

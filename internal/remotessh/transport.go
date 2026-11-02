package remotessh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"botsteam/internal/piruntime"
)

type startAck struct {
	Supervisor string `json:"supervisor"`
	Boot       string `json:"boot"`
	Creation   string `json:"creation"`
}
type remoteTransport struct {
	conn     *connection
	request  StartRequest
	callback RuntimeCallback
	ack      startAck
	mu       sync.Mutex
	receipt  *CleanupReceipt
	input    *remoteInput
	output   *io.PipeReader
	writer   *io.PipeWriter
	events   chan frame
	finished chan struct{}
	drained  chan struct{}
	once     sync.Once
}

func (t *remoteTransport) Stdin() io.WriteCloser { return t.input }
func (t *remoteTransport) Stdout() io.ReadCloser { return t.output }
func (t *remoteTransport) confirmed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.receipt != nil && t.valid(*t.receipt)
}
func (t *remoteTransport) valid(r CleanupReceipt) bool {
	return r.Cleanup == "confirmed" && r.RunHandle == t.request.RunHandle && r.RunNonce == t.request.RunNonce && r.Epoch == t.conn.status.Epoch && t.ack.Supervisor != "" && r.SupervisorInstance == t.ack.Supervisor && t.ack.Boot != "" && r.HostBootIdentity == t.ack.Boot && t.ack.Creation != "" && r.ProcessCreationIdentity == t.ack.Creation && !r.At.IsZero()
}
func (t *remoteTransport) Stop(ctx context.Context) error {
	if !t.confirmed() {
		var r CleanupReceipt
		e := t.conn.peer.call(ctx, t.request.RunHandle, "stop", struct {
			Nonce string `json:"nonce"`
		}{t.request.RunNonce}, &r)
		if e != nil {
			return errors.Join(ErrCleanupUnknown, e)
		}
		t.mu.Lock()
		if t.valid(r) {
			t.receipt = &r
		}
		t.mu.Unlock()
	}
	if !t.confirmed() {
		return ErrCleanupUnknown
	}
	select {
	case <-ctx.Done():
		return errors.Join(ErrCleanupUnknown, ctx.Err())
	case <-t.drained:
		return nil
	}
}
func (t *remoteTransport) Wait() error {
	select {
	case <-t.finished:
		if !t.confirmed() {
			return ErrCleanupUnknown
		}
		return nil
	case <-t.conn.peer.done:
		if t.confirmed() {
			return nil
		}
		return ErrCleanupUnknown
	}
}
func (t *remoteTransport) pump() {
	defer close(t.drained)
	for {
		select {
		case <-t.conn.peer.done:
			t.writer.CloseWithError(ErrCleanupUnknown)
			t.once.Do(func() { close(t.finished) })
			return
		case f := <-t.events:
			switch f.Kind {
			case "rpc_event":
				if !json.Valid(f.Body) {
					t.conn.peer.fail(errors.New("invalid remote Pi JSONL"))
					return
				}
				if _, e := t.writer.Write(append(append([]byte(nil), f.Body...), '\n')); e != nil {
					t.conn.peer.fail(e)
					return
				}
			case "cleanup_receipt":
				var r CleanupReceipt
				if e := json.Unmarshal(f.Body, &r); e != nil {
					t.conn.peer.fail(e)
					return
				}
				t.mu.Lock()
				if t.valid(r) {
					t.receipt = &r
				}
				t.mu.Unlock()
				t.writer.Close()
				t.once.Do(func() { close(t.finished) })
				return
			}
		}
	}
}

type remoteInput struct {
	mu     sync.Mutex
	t      *remoteTransport
	buffer []byte
	closed bool
}

func (i *remoteInput) Write(b []byte) (int, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return 0, io.ErrClosedPipe
	}
	if len(i.buffer)+len(b) > maxFrameBytes/2 {
		return 0, errors.New("Pi command record exceeds remote bound")
	}
	i.buffer = append(i.buffer, b...)
	for {
		n := bytes.IndexByte(i.buffer, '\n')
		if n < 0 {
			break
		}
		record := append(json.RawMessage(nil), i.buffer[:n]...)
		i.buffer = i.buffer[n+1:]
		if len(record) == 0 {
			continue
		}
		if !json.Valid(record) {
			return 0, errors.New("invalid Pi command JSONL")
		}
		ctx, cancel := context.WithTimeout(i.t.conn.ctx, 30*time.Second)
		e := i.t.conn.peer.call(ctx, i.t.request.RunHandle, "rpc_input", record, nil)
		cancel()
		if e != nil {
			return 0, e
		}
	}
	return len(b), nil
}

// Close interrupts future writes but does NOT close the shared SSH channel.
func (i *remoteInput) Close() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.closed = true
	wipe(i.buffer)
	i.buffer = nil
	return nil
}

// TransportFactory freezes request data and registers callbacks BEFORE remote
// start. The Config passed by piruntime is deliberately not read from local
// paths. Each factory is single-use; no retry/replay after uncertain starts.
func (m *Manager) TransportFactory(id string, request StartRequest, callback RuntimeCallback) (piruntime.TransportFactory, error) {
	if request.RunHandle == "" || len(request.RunHandle) > 128 || len(request.RunNonce) < 32 || len(request.RunNonce) > 128 || callback == nil {
		return nil, errors.New("remote Run handle/nonce/callback required")
	}
	if request.Workspace.Kind != "ssh" || request.Workspace.AuthorityID != id {
		return nil, errors.New("workspace authority must match connection ID")
	}
	if len(request.Extension) == 0 || len(request.Extension) > 256*1024 || digest(request.Extension) != request.ExtensionSHA256 {
		return nil, errors.New("pinned remote control extension required")
	}
	for _, tool := range request.AllowedTools {
		lower := strings.ToLower(tool)
		if strings.Contains(lower, "mcp") || strings.Contains(lower, "plugin") || strings.Contains(lower, "computer") || strings.Contains(lower, "catalog") {
			return nil, errors.New("remote MCP/plugin/computer/catalog forbidden")
		}
	}
	raw, e := json.Marshal(request)
	if e != nil || len(raw) > maxFrameBytes/2 {
		return nil, errors.New("remote launch config exceeds bound")
	}
	var frozen StartRequest
	if e = json.Unmarshal(raw, &frozen); e != nil {
		return nil, e
	}
	wipe(raw)
	var mu sync.Mutex
	used := false
	return func(ctx context.Context, _ piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
		mu.Lock()
		if used {
			mu.Unlock()
			return nil, errors.New("remote transport factory already used")
		}
		used = true
		mu.Unlock()
		c, e := m.ready(id)
		if e != nil {
			return nil, e
		}
		r, w := io.Pipe()
		t := &remoteTransport{conn: c, request: frozen, callback: callback, output: r, writer: w, events: make(chan frame, 64), finished: make(chan struct{}), drained: make(chan struct{})}
		t.input = &remoteInput{t: t}
		c.mu.Lock()
		if _, exists := c.runs[frozen.RunHandle]; exists || len(c.runs) >= 128 {
			c.mu.Unlock()
			return nil, errors.New("Run handle reused or connection Run bound exceeded")
		}
		c.runs[frozen.RunHandle] = t
		c.mu.Unlock()
		var ack startAck
		e = c.peer.call(ctx, frozen.RunHandle, "start", frozen, &ack)
		t.mu.Lock()
		t.ack = ack
		t.mu.Unlock()
		// Scrub caller-supplied launch secrets from retained request after sending.
		t.request.Env = nil
		t.request.AgentSettings = nil
		t.request.Extension = nil
		if e != nil {
			r.Close()
			w.Close()
			if errors.Is(e, ErrNotStarted) && !errors.Is(e, ErrCleanupUnknown) {
				c.mu.Lock()
				delete(c.runs, frozen.RunHandle)
				c.mu.Unlock()
				return nil, e // definitive: helper reported no surviving process
			}
			return nil, errors.Join(ErrCleanupUnknown, e)
		}
		if ack.Supervisor == "" || ack.Boot == "" || ack.Creation == "" {
			r.Close()
			w.Close()
			return nil, ErrCleanupUnknown
		}
		go t.pump()
		return t, nil
	}, nil
}
func (m *Manager) NewClient(id string, request StartRequest, callback RuntimeCallback, cfg piruntime.Config) (*piruntime.Client, error) {
	factory, e := m.TransportFactory(id, request, callback)
	if e != nil {
		return nil, e
	}
	cfg.TransportFactory = factory
	return piruntime.NewClient(cfg)
}
func (c *connection) callback(ctx context.Context, f frame) (json.RawMessage, error) {
	if len(f.Body) > 128*1024 {
		return nil, errors.New("runtime callback body exceeds 128 KiB")
	}
	switch f.Kind {
	case "authorize", "release", "tool", "browser", "remote-file", "service-tier", "model-observation":
	default:
		return nil, errors.New("remote callback kind forbidden")
	}
	if f.Kind == "model-observation" && len(f.Body) > 8*1024 {
		return nil, errors.New("model observation exceeds 8 KiB")
	}
	c.mu.Lock()
	t := c.runs[f.Run]
	stage := c.status.Stage
	c.mu.Unlock()
	if t == nil || stage != "ready" || t.confirmed() {
		return nil, errors.New("remote callback has no active local Run binding")
	}
	if f.Kind == "tool" {
		var body struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(f.Body, &body) != nil {
			return nil, errors.New("invalid tool callback")
		}
		allowed := false
		for _, name := range t.request.AllowedTools {
			if name == body.Name {
				allowed = true
			}
		}
		if !allowed {
			return nil, errors.New("tool outside frozen allowlist")
		}
	}
	return t.callback(ctx, f.Kind, f.Body)
}
func (c *connection) event(f frame) error {
	c.mu.Lock()
	t := c.runs[f.Run]
	c.mu.Unlock()
	if t == nil {
		return errors.New("event for unregistered remote Run")
	}
	select {
	case t.events <- f:
		return nil
	default:
		return errors.New("remote Pi event backpressure exceeded")
	}
}

// ReleaseRun returns the fenced, supervisor-confirmed receipt and only then
// forgets the Run. Without a confirmed receipt the registration is retained
// (quarantine evidence) and ErrCleanupUnknown is returned; nothing is inferred.
func (m *Manager) ReleaseRun(id, handle string) (CleanupReceipt, error) {
	c, e := m.get(id)
	if e != nil {
		return CleanupReceipt{}, errors.Join(ErrCleanupUnknown, e)
	}
	c.mu.Lock()
	t := c.runs[handle]
	c.mu.Unlock()
	if t == nil {
		return CleanupReceipt{}, ErrCleanupUnknown
	}
	t.mu.Lock()
	var receipt CleanupReceipt
	confirmed := t.receipt != nil && t.valid(*t.receipt)
	if confirmed {
		receipt = *t.receipt
	}
	t.mu.Unlock()
	if !confirmed {
		return CleanupReceipt{}, ErrCleanupUnknown
	}
	c.mu.Lock()
	if c.runs[handle] == t {
		delete(c.runs, handle)
	}
	c.mu.Unlock()
	return receipt, nil
}

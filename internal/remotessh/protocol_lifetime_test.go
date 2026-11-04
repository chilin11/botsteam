//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProtocolReadOnlyPollingDoesNotExhaustConnection(t *testing.T) {
	var mutations atomic.Int32
	client := pipePeers(t, func(_ context.Context, f frame) (json.RawMessage, error) {
		if f.Kind == "shell_start" {
			mutations.Add(1)
		}
		return json.RawMessage(`{}`), nil
	})
	ctx := context.Background()
	for i := 0; i < 4200; i++ {
		kind := []string{"heartbeat", "shell_poll", "read_chunk"}[i%3]
		if err := client.call(ctx, "run", kind, struct{}{}, nil); err != nil {
			t.Fatalf("read-only request %d closed shared connection: %v", i, err)
		}
	}
	if err := client.call(ctx, "run", "shell_start", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if mutations.Load() != 1 {
		t.Fatal("mutation lost or replayed")
	}
}

func TestProtocolAlreadyCancelledCallDoesNotCloseConnection(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 30; i++ {
		if err := client.call(ctx, "old-run", "shell_poll", struct{}{}, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request: %v", err)
		}
	}
	if err := client.call(context.Background(), "new-model-run", "heartbeat", struct{}{}, nil); err != nil {
		t.Fatalf("ending old Run closed unrelated connection: %v", err)
	}
}

func TestProtocolDuplicateOrChangedMutationIsRejectedWithoutDisconnect(t *testing.T) {
	var calls atomic.Int32
	client := pipePeers(t, func(_ context.Context, f frame) (json.RawMessage, error) {
		if f.Kind == "shell_start" {
			calls.Add(1)
		}
		return json.RawMessage(`{}`), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.call(ctx, "run", "shell_start", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	replies := make(chan frame, 4)
	client.mu.Lock()
	client.pending["1"] = replies
	client.mu.Unlock()
	defer func() { client.mu.Lock(); delete(client.pending, "1"); client.mu.Unlock() }()
	for _, body := range []string{`{}`, `{"command":"different"}`} {
		if err := client.send(ctx, frame{ID: "1", Run: "run", Kind: "shell_start", Body: json.RawMessage(body)}); err != nil {
			t.Fatal(err)
		}
		select {
		case response := <-replies:
			if !strings.Contains(response.Error, "not replayed") {
				t.Fatalf("duplicate not rejected: %+v", response)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("mutation executed %d times", calls.Load())
	}
	if err := client.call(ctx, "other-model-run", "heartbeat", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolMutationsHaveNoConnectionLifetimeQuota(t *testing.T) {
	var calls atomic.Int32
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) {
		calls.Add(1)
		return json.RawMessage(`{}`), nil
	})
	for i := 0; i < 10000; i++ {
		if err := client.call(context.Background(), "fixture-run", "shell_start", struct{}{}, nil); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if calls.Load() != 10000 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestProtocolBusyWorkersKeepHeartbeatAndSharedConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	started := make(chan struct{}, 16)
	client := pipePeers(t, func(ctx context.Context, f frame) (json.RawMessage, error) {
		if f.Kind != "heartbeat" {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return json.RawMessage(`{}`), nil
	})
	results := make(chan error, 16)
	for i := 0; i < 16; i++ {
		go func() { results <- client.call(ctx, "run", "blocked-fixture", struct{}{}, nil) }()
	}
	for i := 0; i < 16; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := client.call(ctx, "other-run", "one-more", struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("expected per-request backpressure: %v", err)
	}
	if err := client.call(ctx, "", "heartbeat", struct{}{}, nil); err != nil {
		t.Fatalf("busy tools blocked heartbeat: %v", err)
	}
	unblock()
	for i := 0; i < 16; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := client.call(ctx, "new-opus-run", "heartbeat", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
}

// Hold the first frame mid-write, to exercise cancellation after enqueueing
// without relying on timing or opening an SSH connection.
type heldFrameWriter struct {
	io.Writer
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (w *heldFrameWriter) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.started); <-w.release })
	return w.Writer.Write(b)
}

func TestProtocolCancelledQueuedAndInflightRequestsKeepSharedConnection(t *testing.T) {
	for _, queued := range []bool{true, false} {
		name := "inflight"
		if queued {
			name = "queued"
		}
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			var mutations atomic.Int32
			client := pipePeers(t, func(_ context.Context, f frame) (json.RawMessage, error) {
				if f.Kind == "shell_start" {
					mutations.Add(1)
				}
				return json.RawMessage(`{}`), nil
			})
			// No writes have occurred yet, so installing the gate is synchronized
			// before the first channel delivery to the writer goroutine.
			gate := &heldFrameWriter{Writer: client.writer, started: make(chan struct{}), release: make(chan struct{})}
			client.writer = gate
			var release sync.Once
			unblock := func() { release.Do(func() { close(gate.release) }) }
			defer unblock()
			oldCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			oldResult := make(chan error, 1)
			first := make(chan error, 1)
			if queued {
				go func() { first <- client.call(ctx, "", "heartbeat", struct{}{}, nil) }()
				select {
				case <-gate.started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			go func() { oldResult <- client.call(oldCtx, "old-gpt-run", "shell_start", struct{}{}, nil) }()
			if queued {
				for len(client.writes) == 0 && ctx.Err() == nil {
					time.Sleep(time.Millisecond)
				}
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
			} else {
				select {
				case <-gate.started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			cancel()
			select {
			case err := <-oldResult:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled request: %v", err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			unblock()
			if queued {
				if err := <-first; err != nil {
					t.Fatal(err)
				}
			}
			if err := client.call(ctx, "new-opus-run", "heartbeat", struct{}{}, nil); err != nil {
				t.Fatalf("old Run cancellation broke the shared connection: %v", err)
			}
			want := int32(1)
			if queued {
				want = 0
			}
			if got := mutations.Load(); got != want {
				t.Fatalf("mutation calls=%d, want=%d (never replay)", got, want)
			}
		})
	}
}

func TestProtocolHealthUsesConnectionTrafficNotTaskLifetime(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	client.mu.Lock()
	client.lastReceived = time.Now().Add(-21 * time.Second)
	client.mu.Unlock()
	if client.responsiveWithin(20 * time.Second) {
		t.Fatal("silent connection considered responsive")
	}
	if err := client.call(context.Background(), "new-model-run", "heartbeat", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if !client.responsiveWithin(20 * time.Second) {
		t.Fatal("valid traffic did not refresh connection health")
	}
}

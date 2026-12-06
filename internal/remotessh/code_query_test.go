//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"botsteam/internal/codequery"
)

func sampleQuery() codequery.Request {
	return codequery.Request{Operation: "go_search", Args: json.RawMessage(`{"query":"RemoteSymbol"}`)}
}

// A fixed executable OUTSIDE the project stands in for installed gopls. The
// actual query runner, MCP exchange, helper frames, and process reaping are real.
func TestCodeQueryRunsOnBoundHelperAndCancelReaps(t *testing.T) {
	r, _, root := toolRunFixture(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	const stub = `#!/bin/sh
set -eu
[ "$1" = mcp ]
IFS= read -r init
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}'
IFS= read -r ready
IFS= read -r call
case "$call" in *go_search*) ;; *) exit 1;; esac
if [ -e slow ]; then printf '%s' "$$" > query.pid; exec /bin/sleep 60; fi
IFS= read -r code < remote.go
printf '{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"%s"}]}}\n' "$code"
`
	if err := os.WriteFile(filepath.Join(bin, "gopls"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	const code = "func RemoteSymbol() {}"
	if err := os.WriteFile(filepath.Join(root, "remote.go"), []byte(code+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := r.CodeQuery(context.Background(), sampleQuery()); err != nil || got.Text != code || got.Truncated {
		t.Fatalf("remote source: %+v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "slow"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := r.CodeQuery(ctx, sampleQuery()); finished <- err }()
	var pid int
	for pid <= 0 {
		b, _ := os.ReadFile(filepath.Join(root, "query.pid"))
		pid, _ = strconv.Atoi(string(b))
		if ctx.Err() != nil {
			t.Fatal("remote query never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query: %v", err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("native process still alive after cancel: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "slow")); err != nil {
		t.Fatal(err)
	}
	if got, err := r.CodeQuery(context.Background(), sampleQuery()); err != nil || got.Text != code {
		t.Fatalf("session after cancel: %+v, %v", got, err)
	}
	if proof, err := r.Stop(context.Background()); err != nil || proof.Cleanup != "confirmed" {
		t.Fatalf("query cleanup: %+v %v", proof, err)
	}
}

func TestCodeQueryOldHelperDoesNotFallBack(t *testing.T) {
	r, _, _ := toolRunFixtureRejecting(t, queryStart)
	if got, err := r.CodeQuery(context.Background(), sampleQuery()); !errors.Is(err, ErrHelperOutdated) || got.Text != "" {
		t.Fatalf("old helper result = %+v, %v", got, err)
	}
}

func TestCodeQueryRequiresRunNonceAndOriginalRoot(t *testing.T) {
	r, _, root := toolRunFixture(t)
	ctx := context.Background()
	if err := r.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	q := sampleQuery()
	for _, binding := range []struct{ handle, nonce string }{{"", r.request.RunNonce}, {"other", r.request.RunNonce}, {r.request.RunHandle, strings.Repeat("b", 48)}} {
		err := r.conn.peer.call(ctx, binding.handle, queryStart, queryRequest{Nonce: binding.nonce, Query: &q}, nil)
		if !errors.Is(err, ErrOffline) {
			t.Fatalf("binding %+v admitted: %v", binding, err)
		}
	}
	if err := r.conn.peer.call(ctx, r.request.RunHandle, queryStart, map[string]any{"nonce": r.request.RunNonce, "query": q, "workspace": r.request.Workspace}, nil); err == nil {
		t.Fatal("caller-supplied workspace accepted")
	}
	if err := os.Rename(root, filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CodeQuery(ctx, q); !errors.Is(err, ErrEscape) {
		t.Fatalf("root replacement accepted: %v", err)
	}
	if _, err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CodeQuery(ctx, q); !errors.Is(err, ErrToolSessionClosed) {
		t.Fatalf("closed run = %v", err)
	}
}

// Delay the native runner's return after cancellation, as a process supervisor
// would while reaping a child. Neither a running poll nor a stop receipt may
// claim completion during that interval. This doesn't need an installed LSP.
func TestCodeQueryStopJoinsAdmittedJobs(t *testing.T) {
	r, h, root := toolRunFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := r.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	live := h.toolRuns[r.request.RunHandle]
	h.mu.Unlock()
	q := sampleQuery()
	entered := make(chan struct{}, 2)
	cancelled := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	drained := make(chan struct{})
	runner := func(ctx context.Context, dir string, _ codequery.Request) (codequery.Result, error) {
		if dir != root {
			t.Errorf("runner root = %s, want %s", dir, root)
		}
		entered <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		select {
		case <-drained:
		case <-release:
		}
		return codequery.Result{}, ctx.Err()
	}
	var token string
	for i := 0; i < 2; i++ {
		var err error
		if token, err = live.startQuery(q, runner); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("runner not entered")
		}
	}
	if _, err := live.startQuery(q, runner); !errors.Is(err, errQueryBusy) {
		t.Fatalf("run oversubscribed: %v", err)
	}
	req := queryRequest{Nonce: r.request.RunNonce, Token: token}
	var poll queryReply
	if err := r.conn.peer.call(ctx, r.request.RunHandle, queryPoll, req, &poll); err != nil || poll.Done {
		t.Fatalf("poll: %+v %v", poll, err)
	}
	if err := r.conn.peer.call(ctx, "", "heartbeat", nil, nil); err != nil {
		t.Fatalf("heartbeat blocked: %v", err)
	}
	result := make(chan error, 1)
	go func() { _, err := r.Stop(ctx); result <- err }()
	for i := 0; i < 2; i++ {
		select {
		case <-cancelled:
		case <-ctx.Done():
			t.Fatal("stop did not cancel runner")
		}
	}
	select {
	case err := <-result:
		t.Fatalf("premature stop: %v", err)
	default:
	}
	if _, err := h.readReceipt(r.request.RunHandle, r.request.RunNonce, h.epoch); err == nil {
		t.Fatal("premature durable proof")
	}
	close(drained)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if rc, err := h.readReceipt(r.request.RunHandle, r.request.RunNonce, h.epoch); err != nil || rc.Cleanup != "confirmed" {
		t.Fatalf("cleanup: %+v %v", rc, err)
	}
}

func TestCodeQueryBusyBeforeStartKeepsRun(t *testing.T) {
	r, h, _ := toolRunFixture(t)
	var starts, stops atomic.Int32
	r.conn.peer = pipePeers(t, func(ctx context.Context, f frame) (json.RawMessage, error) {
		if f.Kind == queryStart && starts.Add(1) == 1 {
			return nil, errors.New("remote callback busy; request not executed")
		}
		if f.Kind == "tools_stop" {
			stops.Add(1)
		}
		return h.handle(ctx, f)
	})
	if _, err := r.CodeQuery(t.Context(), sampleQuery()); err == nil || err.Error() != "remote callback busy; request not executed" {
		t.Fatalf("busy query: %v", err)
	}
	if starts.Load() != 1 || stops.Load() != 0 {
		t.Errorf("starts=%d stops=%d", starts.Load(), stops.Load())
	}
	if out, err := r.Shell(t.Context(), "after-busy", "printf usable", 5); err != nil || out.Output != "usable" {
		t.Fatalf("next tool: %+v, %v", out, err)
	}
}

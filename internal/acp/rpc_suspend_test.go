package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// silentPeer returns a conn whose agent side reads requests and never replies.
func silentPeer(t *testing.T, m *Manager) *conn {
	t.Helper()
	toAgentR, toAgentW := io.Pipe()
	fromAgentR, fromAgentW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, toAgentR) }()
	t.Cleanup(func() { _ = toAgentW.Close(); _ = fromAgentW.Close(); _ = toAgentR.Close() })
	return m.newConn(fromAgentR, toAgentW, func(string, json.RawMessage, func(any, *RPCError)) {})
}

func TestSuspensionWakesEveryRunButCancelStaysLocal(t *testing.T) {
	m := NewManager(t.TempDir())
	a, b, c := silentPeer(t, m), silentPeer(t, m), silentPeer(t, m)

	ctxA, cancelA := context.WithCancel(context.Background())
	errs := map[string]chan error{"a": make(chan error, 1), "b": make(chan error, 1), "c": make(chan error, 1)}
	go func() { errs["a"] <- a.Call(ctxA, "session/prompt", map[string]string{"sessionId": "A"}, nil) }()
	go func() {
		errs["b"] <- b.Call(context.Background(), "session/prompt", map[string]string{"sessionId": "B"}, nil)
	}()
	go func() {
		errs["c"] <- c.Call(context.Background(), "session/prompt", map[string]string{"sessionId": "C"}, nil)
	}()
	time.Sleep(50 * time.Millisecond)

	cancelA()
	if err := <-errs["a"]; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled run: %v", err)
	}
	select {
	case err := <-errs["b"]:
		t.Fatalf("cancelling one Run ended another: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	if err := m.MarkSuspended("test"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"b", "c"} {
		select {
		case err := <-errs[k]:
			if !errors.Is(err, ErrSuspended) {
				t.Fatalf("run %s: want ErrSuspended, got %v", k, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("run %s was not woken by the shared suspension", k)
		}
	}
	if err := a.Call(context.Background(), "session/new", nil, nil); !errors.Is(err, ErrSuspended) {
		t.Fatalf("new call after suspension: %v", err)
	}
	if err := m.ClearSuspension(); err != nil {
		t.Fatal(err)
	}
	// After clearing, a fresh call waits normally and a new suspension wakes it again.
	done := make(chan error, 1)
	go func() { done <- b.Call(context.Background(), "session/prompt", nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	if err := m.MarkSuspended("again"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrSuspended) {
			t.Fatalf("second suspension: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second suspension did not wake the call")
	}
}

// Two real bridges on one account: B's ToS reply must end A's in-flight turn.
func TestBridgeSuspensionEndsOtherInFlightRun(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	cfgA, cfgB := cfg, cfg
	cfgA.SessionID, cfgA.SessionDir = "bt-chat-a", filepath.Join(t.TempDir(), "private-history")
	cfgB.SessionID, cfgB.SessionDir = "bt-chat-b", filepath.Join(t.TempDir(), "private-history")

	type outcome struct {
		err error
		at  time.Time
	}
	doneA := make(chan outcome, 1)
	go func() {
		_, err, _ := runTurn(t, cfgA, "ACP_TEST_PARALLEL check A")
		doneA <- outcome{err, time.Now()}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(log + ".parallel-A"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run A never reached its prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	if _, err, _ := runTurn(t, cfgB, "TOS please"); !isSuspendedFailure(err) {
		t.Fatalf("run B: want account_suspended, got %v", err)
	}
	select {
	case got := <-doneA:
		if !isSuspendedFailure(got.err) {
			t.Fatalf("run A: want account_suspended, got %v", got.err)
		}
		if wait := got.at.Sub(start); wait > 5*time.Second {
			t.Fatalf("run A waited %v for its own agent instead of the shared suspension", wait)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("run A was not ended by the shared suspension")
	}
	if m.Status().Suspended == nil {
		t.Fatal("suspension not recorded")
	}
}

func isSuspendedFailure(err error) bool {
	var failure *piruntime.Failure
	return errors.As(err, &failure) && failure.Code == "account_suspended"
}

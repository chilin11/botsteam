package api

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"botsteam/internal/remotessh"
)

func TestReconnectRetriesOnlyMomentaryNetworkFailures(t *testing.T) {
	oldAttempt, oldDelays := reconnectAttempt, reconnectRetryDelays
	t.Cleanup(func() { reconnectAttempt, reconnectRetryDelays = oldAttempt, oldDelays })
	reconnectRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	tcp := fmt.Errorf("%w: SSH TCP connection failed", remotessh.ErrOffline)

	run := func(results ...error) (int, error) {
		calls := 0
		reconnectAttempt = func(*Server, context.Context, string) error {
			err := results[min(calls, len(results)-1)]
			calls++
			return err
		}
		err := (&Server{}).reconnectWithRetry(context.Background(), "ssh-a")
		return calls, err
	}
	if calls, err := run(tcp, nil); err != nil || calls != 2 {
		t.Fatalf("a host back on the second try must reconnect: calls=%d err=%v", calls, err)
	}
	if calls, err := run(tcp, tcp, tcp, nil); !errors.Is(err, remotessh.ErrOffline) || calls != 3 {
		t.Fatalf("retries are bounded to three tries: calls=%d err=%v", calls, err)
	}
	for _, final := range []error{errNeedsCredential, &reconnectDecision{Stage: "awaiting_host_key"}, fmt.Errorf("%w: saved SSH credential could not be read", remotessh.ErrOffline)} {
		if calls, err := run(final, nil); calls != 1 || err != final {
			t.Fatalf("%v must not be retried: calls=%d err=%v", final, calls, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	reconnectAttempt = func(*Server, context.Context, string) error { calls++; return tcp }
	if err := (&Server{}).reconnectWithRetry(ctx, "ssh-a"); err != tcp || calls != 1 {
		t.Fatalf("a cancelled attempt stops waiting: calls=%d err=%v", calls, err)
	}
}

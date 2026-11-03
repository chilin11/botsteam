package credentialhost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var fixtureScope = Scope{Host: "example.test", Port: 22, User: "alice", HostKey: "SHA256:fixture", Kind: "ssh-password"}

func desktop(t *testing.T, h *Host) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var mu sync.Mutex
	data := map[Scope]string{}
	go func() {
		for ctx.Err() == nil {
			c := h.Poll(ctx)
			if c == nil {
				continue
			}
			out := Result{ID: c.ID, OK: true}
			mu.Lock()
			switch c.Action {
			case "get":
				out.Secret = data[c.Scope]
			case "set":
				data[c.Scope] = c.Secret
			case "forget":
				for key := range data {
					if key.account() == c.Scope.account() {
						delete(data, key)
					}
				}
			case "delete":
				delete(data, c.Scope)
			}
			mu.Unlock()
			h.Complete(out)
			c.Secret = ""
			out.Secret = ""
		}
	}()
	for n := 0; n < 100; n++ {
		h.mu.Lock()
		ready := !h.heartbeat.IsZero()
		h.mu.Unlock()
		if ready {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("desktop never polled")
}
func TestVaultBridgeSessionFallbackAndHostIsolation(t *testing.T) {
	h := New()
	ctx := context.Background()
	if state := h.Put(ctx, fixtureScope, "fixture-password"); state != "session" {
		t.Fatal(state)
	}
	if v, err := h.Get(ctx, fixtureScope); v != "fixture-password" || err != nil {
		t.Fatal(v, err)
	}
	other := fixtureScope
	other.HostKey = "SHA256:other"
	if v, _ := h.Get(ctx, other); v != "" {
		t.Fatal("cross-host disclosure")
	}
	desktop(t, h)
	if state := h.Put(ctx, fixtureScope, "saved-password"); state != "saved" {
		t.Fatal(state)
	}
	h.mu.Lock()
	clear(h.memory)
	h.mu.Unlock()
	if v, err := h.Get(ctx, fixtureScope); v != "saved-password" || err != nil {
		t.Fatal(v, err)
	}
	if err := h.Delete(ctx, fixtureScope); err != nil {
		t.Fatal(err)
	}
	if v, err := h.Get(ctx, fixtureScope); v != "" || err != nil {
		t.Fatal(v, err)
	}
}
func TestCredentialRequestsAreOneShotAndExpiredResultsAreRejected(t *testing.T) {
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.heartbeat = time.Now()
	h.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := h.Get(ctx, fixtureScope); done <- err }()
	c := h.Poll(ctx)
	if c == nil {
		t.Fatal("missing command")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if h.Complete(Result{ID: c.ID, Secret: "late-secret", OK: true}) {
		t.Fatal("expired result accepted")
	}
	if len(h.requests) != 0 {
		t.Fatal("request leaked")
	}
}
func TestDedicatedPromptAnswerCancellationAndNoPersistence(t *testing.T) {
	for _, cancelInput := range []bool{false, true} {
		t.Run(map[bool]string{true: "cancel", false: "answer"}[cancelInput], func(t *testing.T) {
			h := New()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				v, err := h.Ask(ctx, Prompt{Scope: fixtureScope, RunID: "run", TaskID: "task", Command: "fixture"})
				if !cancelInput && v != "fixture-secret" {
					done <- errors.New("missing secret")
					return
				}
				done <- err
			}()
			var p []Prompt
			for n := 0; n < 100; n++ {
				p = h.Pending()
				if len(p) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if len(p) != 1 {
				t.Fatal("missing prompt")
			}
			for n := 0; n < 100; n++ {
				if h.Answer(p[0].ID, "fixture-secret", cancelInput) {
					break
				}
				time.Sleep(time.Millisecond)
			}
			err := <-done
			if cancelInput && !errors.Is(err, ErrCancelled) || !cancelInput && err != nil {
				t.Fatal(err)
			}
			if h.Answer(p[0].ID, "replay", false) || len(h.Pending()) != 0 || len(h.memory) != 0 {
				t.Fatal("prompt retained answer or allowed replay")
			}
		})
	}
}

func TestForgetFencesLateAuthenticationAndCancelsOldPrompts(t *testing.T) {
	h := New()
	desktop(t, h)
	ctx := context.Background()
	revision := h.Revision(fixtureScope)
	h.Put(ctx, fixtureScope, "old-password")
	if err := h.ForgetAccount(ctx, fixtureScope); err != nil {
		t.Fatal(err)
	}
	if state := h.PutAt(ctx, fixtureScope, "late-password", revision); state != "forgotten" {
		t.Fatal(state)
	}
	if v, _ := h.Get(ctx, fixtureScope); v != "" {
		t.Fatal("forgotten password returned")
	}
	promptCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := h.Ask(promptCtx, Prompt{Scope: fixtureScope, RunID: "run"}); done <- err }()
	var p []Prompt
	for n := 0; n < 100; n++ {
		p = h.Pending()
		if len(p) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(p) != 1 {
		t.Fatal("prompt missing")
	}
	cancel()
	if h.Answer(p[0].ID, "late-answer", false) {
		t.Fatal("cancelled prompt accepted")
	}
	<-done
}

func TestQueuedVaultAccessCanBeCancelledWithoutWaitingForHost(t *testing.T) {
	h := New()
	h.operations <- struct{}{}
	defer func() { <-h.operations }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := h.Get(ctx, fixtureScope); done <- err }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled credential read waited for another operation")
	}
}

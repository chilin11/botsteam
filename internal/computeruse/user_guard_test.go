package computeruse

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStandingGrantYieldsToLiveUserInput(t *testing.T) {
	s, h := fake()
	ctx := context.Background()
	clock := time.Unix(100, 0)
	s.now = func() time.Time { return clock }
	if _, err := s.Screenshot(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	click := Action{Action: "click", X: f(10), Y: f(10)}

	if _, err := s.Act(ctx, "r", click); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.requests[len(h.requests)-1]["user_idle_ms"]; ok {
		t.Fatal("an individually approved action must not be gated on user activity")
	}

	clock = clock.Add(700 * time.Millisecond)
	if _, err := s.Act(ctx, "r", click, ActOptions{YieldToUser: true}); err != nil {
		t.Fatal(err)
	}
	sent := h.requests[len(h.requests)-1]
	if sent["user_idle_ms"] != float64(UserIdleWindow.Milliseconds()) || sent["own_input_ago_ms"] != float64(700) {
		t.Fatalf("standing-grant action lacks the user-activity guard: %v", sent)
	}

	delivered := h.delivered
	h.reply = `{"ok":false,"error":"user_active"}`
	if _, err := s.Act(ctx, "r", click, ActOptions{YieldToUser: true}); !errors.Is(err, ErrUserActive) {
		t.Fatalf("user activity must surface as ErrUserActive, got %v", err)
	}
	h.reply = ""
	if h.delivered != delivered {
		t.Fatal("refused action was delivered")
	}
	if _, err := s.Act(ctx, "r", click, ActOptions{YieldToUser: true}); !errors.Is(err, ErrNoScreenshot) {
		t.Fatal("after yielding to the user the next input must start from a new screenshot")
	}
}

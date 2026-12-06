package piruntime

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestQuotaResetSecondsFromFixedShapes(t *testing.T) {
	for raw, want := range map[string]int{
		"429 QUOTA_EXHAUSTED: Antigravity quota for this period is used up. Resets in 4m42s.": 282,
		`429 {"error":{"status":429,"details":[{"retryDelay":"1.5s"}]}}`:                      2,
		`rate limit exceeded, quotaResetDelay: "2h0m0s"`:                                      7200,
		"429 rate limit: Resets in 9000h.":                                                    0, // beyond 7 days: not shown
		"400 INVALID_ARGUMENT: Resets in 5m.":                                                 0, // only quota/rate limit
	} {
		msg, _ := json.Marshal(map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": raw})
		_, _, err := assistantText(msg)
		var f *Failure
		if !errors.As(err, &f) || f.ResetSeconds != want {
			t.Errorf("%q: reset = %+v, want %d", raw, f, want)
		}
	}
	if ResetDelay("Resets in 450ms.") != 0 || ResetDelay("Resets in 3m") != 3*time.Minute {
		t.Fatal("ResetDelay bounds")
	}
}

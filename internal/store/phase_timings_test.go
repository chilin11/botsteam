package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPhaseTimingLegacyAndEventWriteWindow(t *testing.T) {
	var s PhaseSample
	if err := json.Unmarshal([]byte(`{"Dependency":2000000,"Slot":3000000,"Warm":4000000,"Prompts":[{"Run":"run_old"}],"Complete":true}`), &s); err != nil || !s.Complete || s.Dependency != 2*time.Millisecond || s.Slot != 3*time.Millisecond || s.Warm != 4*time.Millisecond || s.Prompts[0].Run != "run_old" {
		t.Fatal(s, err)
	}
	var w EventWriteWindow
	ctx := w.Context(t.Context())
	for i := 0; i < 260; i++ {
		ObserveEventWrite(ctx, time.Duration(i), time.Millisecond, 2, i == 259)
	}
	got := w.Snapshot()
	if len(got) != 256 || got[3].LockWait != 259 || !got[3].Failed || got[3].Rows != 2 {
		t.Fatal(got)
	}
}

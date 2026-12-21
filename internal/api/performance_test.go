package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func TestStatusPerformanceProjection(t *testing.T) {
	var samples []engine.RunPerformance
	for i := 20; i > 0; i-- {
		samples = append(samples, engine.RunPerformance{Runtime: "pi", Location: "local", Attempt: "first", Outcome: "success", Milliseconds: map[string]*float64{"ready_to_sent_ms": new(float64(i)), "/secret/command": new(1.0)}, QueueHighWater: i})
	}
	samples = append(samples, engine.RunPerformance{Runtime: "acp", Location: "ssh", Attempt: "resume", Outcome: "failed", QueueFull: 1, QueueBlocked: time.Millisecond})
	projection := performanceProjection(samples, []store.EventWriteTiming{{LockWait: time.Millisecond, Rows: 8, Failed: true}})
	g := projection["attempts"].(performanceGroup)
	d := g.Phases["ready_to_sent_ms"]
	if d.Samples != 20 || d.Missing != 1 || *d.P50 != 10 || *d.P95 != 19 || g.HighWater != 20 || g.Full != 1 || g.Blocked != 1 || g.Phases["persist_ms"].P95 != nil {
		t.Fatal(g)
	}
	raw, err := json.Marshal(projection)
	if err != nil || strings.Contains(string(raw), "secret") || !strings.Contains(string(raw), `"p95":null`) {
		t.Fatal(err, string(raw))
	}
}

func TestStatusPerformanceMemoryOnly(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	e := engine.NewEngine(db, engine.Options{})
	server := NewServer(db, e, nil)
	if err := e.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/status", nil))
	var body struct {
		Performance json.RawMessage `json:"performance"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Performance) == 0 {
		t.Fatal(w.Body.String())
	}
	for _, bad := range []string{"task_id", "project_id", "run_id", "command", "payload", "path", "credential", "prompt", "token"} {
		if strings.Contains(string(body.Performance), bad) {
			t.Fatal(bad)
		}
	}
}

package api

import (
	"slices"
	"time"

	"botsteam/internal/engine"
	"botsteam/internal/store"
)

type distribution struct {
	Samples int      `json:"samples"`
	Missing int      `json:"missing"`
	P50     *float64 `json:"p50"`
	P95     *float64 `json:"p95"`
}

func percentiles(values []float64, total int) distribution {
	n := len(values)
	d := distribution{Samples: n, Missing: total - n}
	if n != 0 {
		slices.Sort(values)
		d.P50 = new(values[(n*50-1)/100])
		d.P95 = new(values[(n*95-1)/100])
	}
	return d
}

type performanceGroup struct {
	Samples   int                     `json:"samples"`
	Phases    map[string]distribution `json:"phases"`
	HighWater int                     `json:"queue_high_water"`
	Full      int                     `json:"queue_full"`
	Blocked   float64                 `json:"queue_blocked_ms"`
}

func groupPerformance(samples []engine.RunPerformance) performanceGroup {
	g := performanceGroup{Samples: len(samples), Phases: map[string]distribution{}}
	for _, s := range samples {
		g.HighWater = max(g.HighWater, s.QueueHighWater)
		g.Full += s.QueueFull
		g.Blocked += float64(s.QueueBlocked) / float64(time.Millisecond)
	}
	for _, key := range []string{"submit_to_slot_ms", "dependency_wait_ms", "conversation_wait_ms", "slot_wait_ms", "slot_to_ready_ms", "ready_to_send_start_ms", "ready_to_sent_ms", "sent_to_ack_ms", "sent_to_first_text_ms", "first_text_to_commit_ms", "process_stop_ms", "remote_proof_ms", "drain_ms", "persist_ms", "submit_to_terminal_ms"} {
		values := make([]float64, 0, len(samples))
		for _, s := range samples {
			if v := s.Milliseconds[key]; v != nil {
				values = append(values, *v)
			}
		}
		g.Phases[key] = percentiles(values, len(samples))
	}
	return g
}

func performanceProjection(samples []engine.RunPerformance, writes []store.EventWriteTiming) map[string]any {
	grouped := map[string][]engine.RunPerformance{}
	for _, s := range samples {
		key := s.Location + ":" + s.Runtime + ":" + s.Attempt + ":" + s.Outcome
		grouped[key] = append(grouped[key], s)
	}
	groups := map[string]performanceGroup{}
	for key, group := range grouped {
		groups[key] = groupPerformance(group)
	}
	var waits, transactions, rows []float64
	failures := 0
	for _, w := range writes {
		waits = append(waits, float64(w.LockWait)/float64(time.Millisecond))
		transactions = append(transactions, float64(w.Transaction)/float64(time.Millisecond))
		rows = append(rows, float64(w.Rows))
		if w.Failed {
			failures++
		}
	}
	return map[string]any{"attempts": groupPerformance(samples), "groups": groups, "event_writes": map[string]any{"samples": len(writes), "failed": failures, "lock_wait_ms": percentiles(waits, len(writes)), "transaction_ms": percentiles(transactions, len(writes)), "batch_rows": percentiles(rows, len(writes))}}
}

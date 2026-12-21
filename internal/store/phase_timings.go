package store

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"botsteam/internal/core"
)

type PromptSpan struct {
	Run        string
	Start, End time.Time
}
type PhaseSample struct {
	Dependency, Slot, Warm time.Duration
	Prompts                []PromptSpan
	Complete               bool
}

func (s *Store) SavePhases(ctx context.Context, id string, data PhaseSample) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO task_phase_timings(task_id,data) VALUES(?,?)`, id, string(raw))
	return err
}

type PhaseRecord struct {
	ID     string
	Sample *PhaseSample
	Events []core.Event
}

func (s *Store) ReadPhases(ctx context.Context, root string) ([]PhaseRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,coalesce(p.data,'') FROM tasks t LEFT JOIN task_phase_timings p ON t.id=p.task_id WHERE t.parent_id=? ORDER BY t.created_at,t.id`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PhaseRecord{}
	index := map[string]int{}
	for rows.Next() {
		var r PhaseRecord
		var raw string
		if err = rows.Scan(&r.ID, &raw); err != nil {
			return nil, err
		}
		if raw != "" {
			if err = json.Unmarshal([]byte(raw), &r.Sample); err != nil {
				return nil, err
			}
		}
		index[r.ID] = len(out)
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	events, err := s.db.QueryContext(ctx, `SELECT e.task_id,e.run_id,e.type,e.payload,e.created_at FROM tasks t JOIN events e ON e.task_id=t.id WHERE t.parent_id=? AND e.type IN ('permission_pending','permission_allowed','permission_denied','permission_expired','permission_cancelled','question_pending','question_cancelled','question_answered') ORDER BY e.id`, root)
	if err != nil {
		return nil, err
	}
	defer events.Close()
	for events.Next() {
		var ev core.Event
		if err = events.Scan(&ev.TaskID, &ev.RunID, &ev.Type, &ev.Payload, &ev.CreatedAt); err != nil {
			return nil, err
		}
		if i, ok := index[ev.TaskID]; ok {
			out[i].Events = append(out[i].Events, ev)
		}
	}
	return out, events.Err()
}

// EventWriteWindow is independent of the SQLite writer lock. Only event writers
// supply these measurements; pool wait time also includes readers.
type EventWriteWindow struct {
	mu          sync.Mutex
	samples     [256]EventWriteTiming
	next, count int
}

type EventWriteTiming struct {
	LockWait, Transaction time.Duration
	Rows                  int
	Failed                bool
}

type writeWindowKey struct{}

func (w *EventWriteWindow) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, writeWindowKey{}, w)
}

func ObserveEventWrite(ctx context.Context, wait, transaction time.Duration, rows int, failed bool) {
	w, _ := ctx.Value(writeWindowKey{}).(*EventWriteWindow)
	if w == nil {
		return
	}
	w.mu.Lock()
	w.samples[w.next] = EventWriteTiming{wait, transaction, rows, failed}
	w.next = (w.next + 1) % len(w.samples)
	w.count = min(w.count+1, len(w.samples))
	w.mu.Unlock()
}

func (w *EventWriteWindow) Snapshot() []EventWriteTiming {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]EventWriteTiming(nil), w.samples[:w.count]...)
}

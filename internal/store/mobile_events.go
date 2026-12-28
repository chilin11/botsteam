package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"botsteam/internal/core"
)

type MobileGap struct {
	FirstID int64  `json:"first_id"`
	LastID  int64  `json:"last_id"`
	Reason  string `json:"reason"`
}

// Read in root priority order via the task/event index, without a temp sort of
// payloads. Bound unprojected memory independently of the final wire budget.
func (snap *MobileSnapshot) readEvents(ctx context.Context, tx *sql.Tx, ids string) error {
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at FROM json_each(?) a CROSS JOIN events e ON e.task_id=a.value WHERE e.id<=?`, ids, snap.ThroughEventID)
	if err != nil {
		return err
	}
	defer rows.Close()
	size := 0
	for rows.Next() {
		var e core.Event
		if err := rows.Scan(&e.ID, &e.TaskID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
			return err
		}
		root := snap.RootByTask[e.TaskID]
		eventSize := len(e.Payload) + len(e.TaskID) + len(e.RunID) + len(e.Type) + 128
		if size+eventSize > 48<<20 {
			gaps := snap.Gaps[root]
			if len(gaps) == 0 {
				gaps = []MobileGap{{FirstID: e.ID, LastID: e.ID, Reason: "snapshot_limit"}}
			} else {
				gaps[0].FirstID = min(gaps[0].FirstID, e.ID)
				gaps[0].LastID = max(gaps[0].LastID, e.ID)
			}
			snap.Gaps[root] = gaps
			continue
		}
		snap.Events[root] = append(snap.Events[root], e)
		size += eventSize
	}
	return rows.Err()
}
func (snap *MobileSnapshot) OrderedEvents(root string) []core.Event {
	events := snap.Events[root]
	slices.SortFunc(events, func(a, b core.Event) int { return cmp.Compare(a.ID, b.ID) })
	return events
}

type MobileBoundary struct {
	MobileHistory
	Through int64
}

func (s *Store) MobileBoundary(ctx context.Context, m MobileScope, epoch string, after int64) (MobileBoundary, error) {
	var b MobileBoundary
	err := s.mobileRead(ctx, m, epoch, func(tx *sql.Tx, h MobileHistory) error {
		b.MobileHistory = h
		var err error
		b.Through, err = mobileHigh(ctx, tx, m.ProjectID)
		if err == nil && after > b.Through {
			return ErrMobileCursor
		}
		return err
	})
	return b, err
}

type MobileBatch struct {
	Events     []core.Event
	OtherTypes []string
	After      int64
	Full       bool
}

// Other chats contribute only a cursor and an invalidation type, never payloads.
func (s *Store) MobileEvents(ctx context.Context, m MobileScope, epoch string, after, bound int64) (MobileBatch, error) {
	batch := MobileBatch{After: after}
	err := s.mobileRead(ctx, m, epoch, func(tx *sql.Tx, _ MobileHistory) error {
		rows, err := tx.QueryContext(ctx, `SELECT e.id,`+taskPageFilter+`,e.task_id,e.run_id,e.type,CASE WHEN `+taskPageFilter+` THEN e.payload ELSE '' END,e.created_at
 FROM events e CROSS JOIN tasks t ON t.id=e.task_id WHERE t.project_id=?1 AND e.id>?5 AND e.id<=?6 ORDER BY e.id LIMIT 200`, append(m.args(), after, bound)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		size, count := 0, 0
		for rows.Next() {
			var e core.Event
			var match bool
			if err := rows.Scan(&e.ID, &match, &e.TaskID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
				return err
			}
			batch.After = e.ID
			count++
			if match {
				batch.Events = append(batch.Events, e)
				size += len(e.Payload)
			} else {
				batch.OtherTypes = append(batch.OtherTypes, e.Type)
			}
			if count == 200 || size >= 4<<20 {
				batch.Full = true
				break
			}
		}
		return rows.Err()
	})
	return batch, err
}

var ErrThinkingUnavailable = errors.New("thinking detail unavailable")

type MobileThinkingRange struct {
	TaskID, RunID, HistoryEpoch string
	First, Last, After          int64
}

func (s *Store) MobileThinking(ctx context.Context, m MobileScope, r MobileThinkingRange) ([]core.Event, error) {
	events := []core.Event{}
	err := s.mobileRead(ctx, m, r.HistoryEpoch, func(tx *sql.Tx, _ MobileHistory) error {
		if r.TaskID == "" || r.RunID == "" || r.First <= 0 || r.Last < r.First || r.After < 0 || r.After > r.Last {
			return ErrThinkingUnavailable
		}
		var count int64
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+taskPageFilter+` AND e.task_id=?5 AND e.run_id=?6 AND e.id BETWEEN ?7 AND ?8 AND e.type IN ('thinking_delta','reasoning_delta')`, append(m.args(), r.TaskID, r.RunID, r.First, r.Last)...).Scan(&count)
		if err != nil {
			return err
		}
		if count != r.Last-r.First+1 {
			return ErrThinkingUnavailable
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,task_id,run_id,type,payload,created_at FROM events WHERE task_id=? AND run_id=? AND type IN ('thinking_delta','reasoning_delta') AND id BETWEEN ? AND ? AND id>? ORDER BY id LIMIT 128`, r.TaskID, r.RunID, r.First, r.Last, r.After)
		if err != nil {
			return err
		}
		defer rows.Close()
		size := 0
		for rows.Next() {
			var e core.Event
			if err := rows.Scan(&e.ID, &e.TaskID, &e.RunID, &e.Type, &e.Payload, &e.CreatedAt); err != nil {
				return err
			}
			events = append(events, e)
			size += len(e.Payload)
			if size > 256<<10 {
				break
			}
		}
		return rows.Err()
	})
	return events, err
}

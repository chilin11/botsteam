package store

import (
	"context"
	"errors"
	"time"

	"botsteam/internal/core"
)

const (
	MaxDeltaRows  = 8
	MaxDeltaBytes = 32 << 10
)

type Delta struct {
	Type, Payload string
	CreatedAt     time.Time
}

// RecordDeltaBatch accepts one Run's adjacent, already assembled segments.
// A single oversized segment uses the same autocommit path as RecordEvent.
func (s *Store) RecordDeltaBatch(ctx context.Context, taskID, runID string, deltas []Delta) (events []core.Event, err error) {
	if taskID == "" || runID == "" || len(deltas) == 0 || len(deltas) > MaxDeltaRows {
		return nil, errors.New("invalid event batch")
	}
	total := 0
	for _, d := range deltas {
		if d.Type != "text_delta" && d.Type != "thinking_delta" {
			return nil, errors.New("non-delta event in batch")
		}
		total += len(d.Payload)
		if len(deltas) > 1 && total > MaxDeltaBytes {
			return nil, errors.New("oversized event batch")
		}
	}
	if len(deltas) == 1 {
		d := deltas[0]
		ev, err := s.recordEvent(ctx, taskID, runID, d.Type, d.Payload, d.CreatedAt)
		if err != nil {
			return nil, err
		}
		return []core.Event{*ev}, nil
	}
	var committedProject string
	finish := s.beginEventWrite(ctx, len(deltas))
	defer func() { finish(committedProject, err) }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, insertEventSQL)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	events = make([]core.Event, 0, len(deltas))
	for _, d := range deltas {
		at := d.CreatedAt.UTC()
		if at.IsZero() {
			at = time.Now().UTC()
		}
		res, err := stmt.ExecContext(ctx, taskID, runID, d.Type, d.Payload, at)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, errors.New("delta not inserted")
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		events = append(events, core.Event{ID: id, TaskID: taskID, RunID: runID, Type: d.Type, Payload: d.Payload, CreatedAt: at})
	}
	project, err := eventProject(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	committedProject = project
	return events, nil
}

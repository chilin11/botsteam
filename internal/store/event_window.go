package store

import (
	"context"
	"encoding/json"
	"errors"

	"botsteam/internal/core"
)

const (
	MaxWindowRadius = 60
	MaxWindowBytes  = 512 * 1024
)

// EventWindow is a contiguous, gap-preserving slice around a target event ID so
// searching and jumping to distant history never pulls hundreds of intermediate
// events and never exceeds the transfer byte budget.
type EventWindow struct {
	Events     []core.Event `json:"events"`
	AroundID   int64        `json:"around_id"`
	FirstID    int64        `json:"first_id"`
	LastID     int64        `json:"last_id"`
	GapBefore  int          `json:"gap_before"`
	GapAfter   int          `json:"gap_after"`
	Truncated  bool         `json:"truncated,omitempty"`
	TotalBytes int          `json:"total_bytes"`
}

func encodedEventBytes(ev core.Event) int {
	raw, err := json.Marshal(ev)
	if err != nil {
		return len(ev.Payload) + len(ev.Type) + len(ev.TaskID) + len(ev.RunID) + 96
	}
	return len(raw) + 2
}

// ListConversationEventsWindow returns a strictly contiguous window centered on
// aroundID within the conversation scope, enforcing both row and JSON byte
// budgets (MaxWindowBytes) with zero internal holes and exact gap counts.
func (s *Store) ListConversationEventsWindow(ctx context.Context, projectID, conversationID string, aroundID int64, radius int, projectors ...func(core.Event) core.Event) (*EventWindow, error) {
	if projectID == "" {
		return nil, errors.New("project_id required")
	}
	if aroundID <= 0 {
		return nil, errors.New("around_id required")
	}
	if radius <= 0 {
		radius = 30
	}
	if radius > MaxWindowRadius {
		radius = MaxWindowRadius
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	where, args := historyScope(projectID, conversationID)
	beforeRows, err := s.db.QueryContext(ctx,
		`SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where+` AND e.id<=? ORDER BY e.id DESC LIMIT ?`,
		append(append([]any{}, args...), aroundID, radius+1)...,
	)
	if err != nil {
		return nil, err
	}
	var before []core.Event
	for beforeRows.Next() {
		var ev core.Event
		if err = beforeRows.Scan(&ev.ID, &ev.TaskID, &ev.RunID, &ev.Type, &ev.Payload, &ev.CreatedAt); err != nil {
			beforeRows.Close()
			return nil, err
		}
		before = append(before, ev)
	}
	if err = beforeRows.Err(); err != nil {
		beforeRows.Close()
		return nil, err
	}
	beforeRows.Close()
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}

	afterRows, err := s.db.QueryContext(ctx,
		`SELECT e.id,e.task_id,e.run_id,e.type,e.payload,e.created_at FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where+` AND e.id>? ORDER BY e.id ASC LIMIT ?`,
		append(append([]any{}, args...), aroundID, radius)...,
	)
	if err != nil {
		return nil, err
	}
	var after []core.Event
	for afterRows.Next() {
		var ev core.Event
		if err = afterRows.Scan(&ev.ID, &ev.TaskID, &ev.RunID, &ev.Type, &ev.Payload, &ev.CreatedAt); err != nil {
			afterRows.Close()
			return nil, err
		}
		after = append(after, ev)
	}
	if err = afterRows.Err(); err != nil {
		afterRows.Close()
		return nil, err
	}
	afterRows.Close()

	combined := append(before, after...)
	// Redact and project historical payloads before computing the wire budget
	// or truncating an anchor; a suffix may be part of a credential value.
	for i := range combined {
		for _, project := range projectors {
			combined[i] = project(combined[i])
		}
	}
	win := &EventWindow{
		Events:   []core.Event{},
		AroundID: aroundID,
	}
	if len(combined) == 0 {
		return win, nil
	}

	// Pick the anchor index: exact aroundID match, or nearest event <= aroundID.
	anchor := len(before) - 1
	if anchor < 0 {
		anchor = 0
	}
	for i, ev := range combined {
		if ev.ID == aroundID {
			anchor = i
			break
		}
	}

	// Reserve envelope headroom so the serialized JSON response never exceeds MaxWindowBytes.
	const envelopeReserve = 512
	budget := MaxWindowBytes - envelopeReserve
	truncated := false

	// Always include the anchor event, bounding its payload copy if a single
	// event alone would breach the window transfer budget.
	center := combined[anchor]
	centerSize := encodedEventBytes(center)
	if centerSize > budget {
		maxPayload := budget - 512
		if maxPayload < 1024 {
			maxPayload = 1024
		}
		center.Payload = BoundText(center.Payload, maxPayload)
		centerSize = encodedEventBytes(center)
		// JSON escaping (e.g. control chars/quotes) can expand payload bytes; tighten if needed.
		for centerSize > budget && maxPayload > 256 {
			maxPayload = maxPayload * 3 / 4
			center.Payload = BoundText(center.Payload, maxPayload)
			centerSize = encodedEventBytes(center)
		}
		combined[anchor] = center
		truncated = true
	}

	// Expand strictly contiguously outward from anchor so there are NEVER internal holes.
	left, right := anchor, anchor
	totalBytes := centerSize
	canLeft, canRight := left > 0, right+1 < len(combined)
	for canLeft || canRight {
		progressed := false
		if canLeft {
			sz := encodedEventBytes(combined[left-1])
			if totalBytes+sz <= budget {
				left--
				totalBytes += sz
				progressed = true
				canLeft = left > 0
			} else {
				canLeft = false
				truncated = true
			}
		}
		if canRight {
			sz := encodedEventBytes(combined[right+1])
			if totalBytes+sz <= budget {
				right++
				totalBytes += sz
				progressed = true
				canRight = right+1 < len(combined)
			} else {
				canRight = false
				truncated = true
			}
		}
		if !progressed {
			break
		}
	}

	out := append([]core.Event(nil), combined[left:right+1]...)
	win.Events = out
	win.FirstID = out[0].ID
	win.LastID = out[len(out)-1].ID
	win.Truncated = truncated
	win.TotalBytes = totalBytes
	_ = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where+` AND e.id<?`,
		append(append([]any{}, args...), win.FirstID)...,
	).Scan(&win.GapBefore)
	_ = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events e JOIN tasks t ON t.id=e.task_id WHERE `+where+` AND e.id>?`,
		append(append([]any{}, args...), win.LastID)...,
	).Scan(&win.GapAfter)
	return win, nil
}

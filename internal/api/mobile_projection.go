package api

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf16"

	"botsteam/internal/core"
)

type mobileEvent struct {
	core.Event
	FirstID        int64     `json:"first_id"`
	FirstCreatedAt time.Time `json:"first_created_at"`
	MergedCount    int       `json:"merged_count"`
}

type thinkingSummary struct {
	FirstEventID int64 `json:"first_event_id"`
	LastEventID  int64 `json:"last_event_id"`
	CharsUTF16   int   `json:"chars_utf16"`
	Available    bool  `json:"available"`
}

func mobilePreview(e core.Event) core.Event {
	e = projectReplayEvent(e)
	switch e.Type {
	case "tool_execution_start", "tool_execution_end", "tool_execution_update":
		tool := mobileToolFields(e.Payload)
		if id, _ := tool["toolCallId"].(string); id == "" {
			e.Type, e.Payload = "mobile_event_omitted", "{}"
			return e
		}
		tool["type"] = e.Type
		b, _ := json.Marshal(tool)
		e.Payload = string(b)
	case "thinking_delta", "reasoning_delta":
	default:
		e = projectMobileEvent(e)
	}
	return e
}

func mobileProjection(events []core.Event) []mobileEvent {
	out := []mobileEvent{}
	for i := 0; i < len(events); {
		e := mobilePreview(events[i])
		i++
		v := mobileEvent{Event: e, FirstID: e.ID, FirstCreatedAt: e.CreatedAt, MergedCount: 1}
		thinking := e.Type == "thinking_delta" || e.Type == "reasoning_delta"
		if thinking || e.Type == "text_delta" {
			var text strings.Builder
			chars, size := 0, 0
			for {
				if thinking {
					for _, r := range v.Payload {
						chars += utf16.RuneLen(r)
					}
				} else {
					text.WriteString(v.Payload)
				}
				size += len(v.Payload)
				if i == len(events) || v.MergedCount >= 128 || v.RunID == "" {
					break
				}
				next := events[i]
				if next.ID != v.ID+1 || next.TaskID != v.TaskID || next.RunID != v.RunID || next.Type != e.Type || size+len(next.Payload) > 32<<10 {
					break
				}
				v.Event = mobilePreview(next)
				v.MergedCount++
				i++
			}
			if thinking {
				available := v.RunID != "" && size <= thinkingEventBudget
				// A merged group is at most 32 KiB; check larger single records
				// against the detail endpoint before replacing their payload.
				if available && v.MergedCount == 1 && size+len(v.RunID)+len(v.TaskID) > thinkingEventBudget/6-512 {
					raw, err := json.Marshal(v)
					available = err == nil && len(raw)+1 <= thinkingEventBudget
				}
				v.Type = "thinking_summary"
				b, _ := json.Marshal(thinkingSummary{v.FirstID, v.ID, chars, available})
				v.Payload = string(b)
			} else {
				v.Payload = text.String()
			}
		}
		if b, err := json.Marshal(v); err != nil || len(b) > 512<<10 {
			v.Type = "mobile_event_omitted"
			v.Payload = "{}"
		}
		out = append(out, v)
	}
	return out
}

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
	"encoding/json"
)

// Project the already-redacted wire event for opt-in mobile clients. The event
// ID and run ownership stay intact; the persisted event and desktop are unchanged.
func projectMobileEvent(event core.Event) core.Event {
	const wireBudget = 512 * 1024 // leave room for the 1 MiB client's SSE envelope
	tool := event.Type == "tool_execution_start" || event.Type == "tool_execution_end"
	if !tool || len(event.Payload) < 16*1024 {
		// Below this threshold even worst-case JSON escaping fits the wire budget.
		if len(event.Payload) < wireBudget/6-1024 {
			return event
		}
		if wire, err := json.Marshal(event); err == nil && len(wire) <= wireBudget {
			return event
		}
	}
	if tool {
		output := mobileToolFields(event.Payload)
		if id, ok := output["toolCallId"].(string); ok && id != "" && len(id) <= 256 {
			payload, _ := json.Marshal(output)
			event.Payload = string(payload)
			return event
		}
	}
	// Do not silently skip or relabel an authoritative non-tool record. Keep
	// its cursor and show a persistent history-gap warning; later turns still sync.
	event.Type, event.Payload = "mobile_event_omitted", "{}"
	return event
}

// Both mobile protocols project only these fields, after replay redaction.
func mobileToolFields(payload string) map[string]any {
	var input map[string]json.RawMessage
	if json.Unmarshal([]byte(payload), &input) != nil {
		return nil
	}
	output := map[string]any{"mobilePreview": true}
	for _, key := range []string{"toolCallId", "toolName", "type", "summary"} {
		var text string
		if json.Unmarshal(input[key], &text) == nil {
			limit := 1024
			if key == "summary" {
				limit = 4096
			}
			if key == "toolCallId" && len(text) > limit {
				return nil
			}
			output[key] = store.BoundText(text, limit)
		}
	}
	for _, key := range []string{"isError", "outcomeUnconfirmed", "outputTruncated", "commandTruncated", "itemsClipped", "resultIncomplete"} {
		var value bool
		if json.Unmarshal(input[key], &value) == nil {
			output[key] = value
		}
	}
	var items []engine.ToolItem
	if len(input["toolItems"]) <= 4608 && json.Unmarshal(input["toolItems"], &items) == nil && len(items) <= 32 {
		safe := items[:0]
		for _, item := range items {
			if item.Safe() {
				safe = append(safe, item)
			}
		}
		if len(safe) > 0 {
			output["toolItems"] = safe
		}
	}
	for _, key := range []string{"batchItems", "batchComplete"} {
		var n int
		if json.Unmarshal(input[key], &n) == nil && n >= 0 && n <= 20 {
			output[key] = n
		}
	}
	var exit *int
	if json.Unmarshal(input["exitCode"], &exit) == nil && exit != nil {
		output["exitCode"] = *exit
	}
	var changes *struct {
		Added   int64 `json:"added"`
		Removed int64 `json:"removed"`
	}
	if json.Unmarshal(input["changes"], &changes) == nil && changes != nil {
		output["changes"] = changes
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(input["args"], &args) == nil {
		preview := map[string]string{}
		for _, key := range []string{"command", "path", "pattern", "glob", "query", "title", "action", "url", "assigned_employee_id", "offset", "limit"} {
			var value string
			if json.Unmarshal(args[key], &value) == nil {
				preview[key] = store.BoundText(value, 1024)
			}
		}
		for _, key := range []string{"operation", "include"} {
			var value string
			if json.Unmarshal(args[key], &value) == nil && len(value) <= 128 {
				preview[key] = value
			}
		}
		output["args"] = preview
	}
	return output
}

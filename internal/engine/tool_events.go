package engine

import (
	"botsteam/internal/store"
	"encoding/json"
)

// Do not byte-truncate raw tool JSON: a large write/read used to erase metadata
// and leave invalid event payloads. Persist a bounded, valid activity envelope.
func toolEventPayload(raw []byte) string {
	var event struct {
		Type       string                     `json:"type"`
		ToolName   string                     `json:"toolName"`
		ToolCallID string                     `json:"toolCallId"`
		Args       map[string]json.RawMessage `json:"args"`
		IsError    bool                       `json:"isError"`
		Result     struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return `{"type":"invalid_tool_event"}`
	}
	args := map[string]string{}
	for _, key := range []string{"path", "command", "assigned_employee_id", "title", "plugin_id", "tool", "task_id", "query", "action", "app", "keys"} {
		var value string
		if json.Unmarshal(event.Args[key], &value) == nil {
			args[key] = store.BoundText(value, 1024)
		}
	}
	for _, key := range []string{"offset", "limit"} {
		var value json.Number
		if json.Unmarshal(event.Args[key], &value) == nil {
			if n, err := value.Int64(); err == nil && n >= 0 {
				args[key] = value.String()
			}
		}
	}
	summary := ""
	// File contents/diffs are artifacts, not activity logs (including legacy Pi results).
	fileTool := event.ToolName == "read" || event.ToolName == "write" || event.ToolName == "edit"
	privateResult := event.ToolName == "Browser" || event.ToolName == "BrowserPreview"
	if !fileTool && !privateResult {
		for _, content := range event.Result.Content {
			if content.Type == "text" {
				summary = store.BoundText(summary+content.Text, 2048)
			}
		}
	}
	out := map[string]any{"type": store.BoundText(event.Type, 128), "toolName": store.BoundText(event.ToolName, 256), "toolCallId": store.BoundText(event.ToolCallID, 256), "args": args, "isError": event.IsError, "summary": summary}
	encoded, _ := json.Marshal(out)
	// JSON escaping can multiply byte sizes. Shrink fields and re-encode, never
	// truncate encoded JSON. Keep call identity and failure status intact.
	for limit := 512; len(encoded) > 8192; limit /= 2 {
		for key, value := range args {
			args[key] = store.BoundText(value, limit)
		}
		out["summary"] = store.BoundText(summary, limit)
		encoded, _ = json.Marshal(out)
	}
	return string(encoded)
}

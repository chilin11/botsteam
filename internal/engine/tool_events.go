package engine

import (
	"botsteam/internal/store"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

var activitySecrets = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(\b(?:Bearer|Basic)\s+)[\w.+/=-]+`),
	regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|password|secret|authorization)["']?\s*[=:]\s*)(?:"[^"]*"|'[^']*'|[^\s;&]+)`),
	regexp.MustCompile(`(?i)((?:--api-key|--token|--password|--secret)\s+)(?:"[^"]*"|'[^']*'|[^\s;&]+)`),
	regexp.MustCompile(`(?i)\bsk-[a-z\d_-]{12,}`),
}

func activityRedact(value string) string {
	for i, pattern := range activitySecrets {
		replacement := "${1}[redacted]"
		if i == len(activitySecrets)-1 {
			replacement = "[redacted]"
		}
		value = pattern.ReplaceAllString(value, replacement)
	}
	return value
}

func activityText(value string, limit int) string {
	return store.BoundText(activityRedact(value), limit)
}

// Preserve the identifying filename even when the persisted path must be bounded.
// The embedded marker also prevents this abbreviated path becoming a file link.
func activityPath(value string, limit int) string {
	value = activityRedact(value)
	if len(value) <= limit || limit < 32 {
		return store.BoundText(value, limit)
	}
	start := len(value) - limit/2
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return store.BoundText(value, limit-limit/2) + value[start:]
}

// Never truncate raw JSON or persist arbitrary tool details. File bodies/patches
// stay out of events; successful executor-provided numbers are projected alone.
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
			Details    map[string]json.RawMessage `json:"details"`
			Structured map[string]json.RawMessage `json:"structuredContent"`
			IsError    bool                       `json:"isError"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return `{"type":"invalid_tool_event"}`
	}
	event.IsError = event.IsError || event.Result.IsError
	args := map[string]string{}
	out := map[string]any{"type": store.BoundText(event.Type, 128), "toolName": store.BoundText(event.ToolName, 256), "toolCallId": store.BoundText(event.ToolCallID, 256), "args": args, "isError": event.IsError}
	// Memory arguments/results can be private across Bots. Never mirror their
	// title, query, body or errors into the generic public execution stream.
	if strings.HasPrefix(event.ToolName, "memory_") {
		encoded, _ := json.Marshal(out)
		return string(encoded)
	}
	for _, key := range []string{"path", "command", "assigned_employee_id", "title", "plugin_id", "tool", "task_id", "query", "pattern", "glob", "action", "app", "keys"} {
		var value string
		if json.Unmarshal(event.Args[key], &value) == nil {
			args[key] = activityText(value, 1024)
			if key == "path" {
				args[key] = activityPath(value, 1024)
			}
			if key == "command" && strings.HasSuffix(args[key], "\n[bounded]") {
				out["commandTruncated"] = true
			}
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
	fileTool := event.ToolName == "read" || event.ToolName == "write" || event.ToolName == "edit"
	privateResult := event.ToolName == "Browser" || event.ToolName == "BrowserPreview"
	summary := ""
	if !fileTool && !privateResult {
		for _, content := range event.Result.Content {
			if content.Type == "text" {
				summary = activityText(summary+content.Text, 2048)
			}
		}
	}
	out["summary"] = summary
	ended := event.Type == "tool_execution_end"
	if ended && !event.IsError && (event.ToolName == "write" || event.ToolName == "edit") {
		var changes struct {
			Added   *int64 `json:"added"`
			Removed *int64 `json:"removed"`
		}
		if json.Unmarshal(event.Result.Details["changes"], &changes) == nil && changes.Added != nil && changes.Removed != nil && *changes.Added >= 0 && *changes.Removed >= 0 && *changes.Added <= 9007199254740991 && *changes.Removed <= 9007199254740991 {
			out["changes"] = map[string]int64{"added": *changes.Added, "removed": *changes.Removed}
		}
	}
	if event.ToolName == "bash" || event.ToolName == "powershell" {
		if ended {
			// Pinned Pi uses structuredContent.exit_code; older runtimes may use
			// details.exitCode. Missing/unparseable remains absent, including success.
			for _, value := range []json.RawMessage{event.Result.Structured["exit_code"], event.Result.Details["exitCode"]} {
				var code *int64
				if json.Unmarshal(value, &code) == nil && code != nil && *code >= -2147483648 && *code <= 2147483647 {
					out["exitCode"] = *code
					if *code != 0 {
						out["isError"] = true
					}
					break
				}
			}
		}
		var truncated bool
		json.Unmarshal(event.Result.Structured["truncated"], &truncated)
		var legacy struct {
			Truncated bool `json:"truncated"`
		}
		json.Unmarshal(event.Result.Details["truncation"], &legacy)
		out["outputTruncated"] = truncated || legacy.Truncated || strings.Contains(summary, "[bounded]")
	}
	encoded, _ := json.Marshal(out)
	// JSON escaping can multiply byte sizes. Re-encode with smaller text fields,
	// retaining call identity, status, numeric metadata and explicit truncation.
	for limit := 512; len(encoded) > 8192; limit /= 2 {
		for key, value := range args {
			args[key] = store.BoundText(value, limit)
			if key == "path" {
				args[key] = activityPath(value, limit)
			}
			if key == "command" && args[key] != value {
				out["commandTruncated"] = true
			}
		}
		bounded := store.BoundText(summary, limit)
		if bounded != summary {
			out["outputTruncated"] = true
		}
		out["summary"] = bounded
		encoded, _ = json.Marshal(out)
	}
	return string(encoded)
}

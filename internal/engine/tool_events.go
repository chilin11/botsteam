package engine

import (
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"encoding/json"
	"net/url"
	"strings"
	"unicode/utf8"
)

func activityRedact(value string) string {
	if strings.Contains(strings.ToLower(value), "btlog://") {
		return "[private run log]"
	}
	return permissions.RedactAuditText(value)
}

// browserActivityURL keeps a Browser page address as origin + path: query
// strings and fragments may carry tokens and never reach SQLite or SSE.
func browserActivityURL(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" { // userinfo is dropped below
		return ""
	}
	return activityText(u.Scheme+"://"+u.Host+u.EscapedPath(), 512)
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
		Type               string                     `json:"type"`
		ToolName           string                     `json:"toolName"`
		ToolCallID         string                     `json:"toolCallId"`
		Args               map[string]json.RawMessage `json:"args"`
		ChangedPaths       []string                   `json:"changedPaths"`
		IsError            bool                       `json:"isError"`
		OutcomeUnconfirmed bool                       `json:"outcomeUnconfirmed"`
		Result             struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			// Decoded leniently below: tools with an output schema may return a
			// non-object structuredContent. Pinned Pi 1.5.2 native read returns
			// the file text as a string; strict decoding dropped every local read.
			RawDetails    json.RawMessage `json:"details"`
			RawStructured json.RawMessage `json:"structuredContent"`
			IsError       bool            `json:"isError"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return `{"type":"invalid_tool_event"}`
	}
	var details, structured map[string]json.RawMessage
	_ = json.Unmarshal(event.Result.RawDetails, &details)
	_ = json.Unmarshal(event.Result.RawStructured, &structured)
	event.IsError = event.IsError || event.Result.IsError
	args := map[string]string{}
	out := map[string]any{"type": activityText(event.Type, 128), "toolName": activityText(event.ToolName, 256), "toolCallId": activityText(event.ToolCallID, 256), "args": args, "isError": event.IsError}
	if event.Type == "tool_execution_end" && event.OutcomeUnconfirmed {
		out["outcomeUnconfirmed"] = true
	}
	// Memory arguments/results can be private across Bots. Never mirror their
	// title, query, body or errors into the generic public execution stream.
	if strings.HasPrefix(event.ToolName, "memory_") {
		if event.ToolName == "memory_search" && event.Type == "tool_execution_end" && event.IsError {
			reason := "unclassified"
			if len(event.Result.Content) == 1 && event.Result.Content[0].Type == "text" {
				// Pi returns thrown bridge errors as text. Exact matches only: never
				// include a query, ref, cursor, result body or raw exception here.
				switch strings.TrimPrefix(event.Result.Content[0].Text, "Error: ") {
				case errMemoryArgs.Error(), errMemoryRef.Error(), errMemoryQuery.Error():
					reason = "invalid_arguments"
				case errMemoryCursor.Error():
					reason = "invalid_cursor"
				case errMemoryChanged.Error():
					reason = "revision_changed"
				case store.ErrMemoryNotFound.Error():
					reason = "unavailable"
				case errMemoryPageSize.Error():
					reason = "page_budget"
				}
			}
			out["memoryErrorCode"] = reason
		}
		encoded, _ := json.Marshal(out)
		return string(encoded)
	}
	shell := event.ToolName == "bash" || event.ToolName == "powershell"
	privateLog := false
	for _, key := range []string{"path", "file_path", "filePath", "log_ref"} {
		var value string
		if json.Unmarshal(event.Args[key], &value) == nil && strings.Contains(strings.ToLower(value), "btlog://") {
			privateLog = true
		}
	}
	if privateLog {
		event.Args = nil
		event.ChangedPaths = nil
	}
	for _, key := range []string{"path", "command", "assigned_employee_id", "title", "plugin_id", "tool", "task_id", "query", "pattern", "glob", "action", "app", "keys"} {
		var value string
		if json.Unmarshal(event.Args[key], &value) == nil {
			limit := 1024
			if shell && key == "command" {
				limit = 8192
			}
			args[key] = activityText(value, limit)
			if key == "path" {
				args[key] = activityPath(value, 1024)
			}
			if key == "command" && strings.HasSuffix(args[key], "\n[bounded]") {
				out["commandTruncated"] = true
			}
		}
	}
	if event.ToolName == "GenerateImages" && event.Args != nil {
		path, ok := event.Args["output_path"]
		var value string
		if ok || event.Args["prompt"] != nil {
			out["fileOutput"] = ok && (json.Unmarshal(path, &value) != nil || strings.TrimSpace(value) != "")
		}
	}
	if event.ToolName == "Browser" {
		if address := browserActivityURL(event.Args["url"]); address != "" {
			args["url"] = address
		}
	}
	keys := []string{"offset", "limit"}
	if event.ToolName == "task_result" {
		keys = append(keys, "reply_offset", "reply_limit")
	}
	for _, key := range keys {
		var value json.Number
		if json.Unmarshal(event.Args[key], &value) == nil {
			if n, err := value.Int64(); err == nil && n >= 0 {
				args[key] = value.String()
			}
		}
	}
	fileTool := event.ToolName == "read" || event.ToolName == "write" || event.ToolName == "edit"
	// A codemode script's output can carry file bodies or private memory that
	// its nested calls returned; those calls are recorded on their own rows.
	privateResult := privateLog || structured["run_log"] != nil || structured["log_ref"] != nil || details["log_ref"] != nil ||
		event.ToolName == "grep" || event.ToolName == "task_wait" || event.ToolName == "task_stop" || (shell && structured["job_id"] != nil) ||
		event.ToolName == "Browser" || event.ToolName == "BrowserPreview" || event.ToolName == "codemode" || event.ToolName == "task_result"
	summary := ""
	if !fileTool && !privateResult {
		var text strings.Builder
		for _, content := range event.Result.Content {
			if content.Type == "text" {
				text.WriteString(content.Text)
			}
		}
		limit := 2048
		if shell {
			limit = 8192
		}
		if !shell || (!strings.Contains(text.String(), `"log_ref"`) && !strings.Contains(text.String(), `"total_lines"`)) {
			summary = activityText(text.String(), limit)
		}
	}
	out["summary"] = summary
	ended := event.Type == "tool_execution_end"
	if ended && !event.IsError && (event.ToolName == "write" || event.ToolName == "edit") {
		if !event.OutcomeUnconfirmed && len(event.ChangedPaths) <= 8 {
			paths := make([]string, 0, len(event.ChangedPaths))
			budget := 2048 // JSON-escaped budget; metadata is not shrunk by the fallback below.
			for _, path := range event.ChangedPaths {
				if path != "" && len(path) <= 512 && path == activityRedact(path) {
					encoded, _ := json.Marshal(path)
					if len(encoded)+1 > budget {
						continue
					}
					budget -= len(encoded) + 1
					paths = append(paths, path)
				}
			}
			if len(paths) > 0 {
				out["changedPaths"] = paths
			}
			if len(paths) != len(event.ChangedPaths) {
				out["pathsIncomplete"] = true
			}
		} else if len(event.ChangedPaths) > 0 {
			out["pathsIncomplete"] = true
		}
		var changes struct {
			Added   *int64 `json:"added"`
			Removed *int64 `json:"removed"`
		}
		if json.Unmarshal(details["changes"], &changes) == nil && changes.Added != nil && changes.Removed != nil && *changes.Added >= 0 && *changes.Removed >= 0 && *changes.Added <= 9007199254740991 && *changes.Removed <= 9007199254740991 {
			out["changes"] = map[string]int64{"added": *changes.Added, "removed": *changes.Removed}
		}
	}
	if shell {
		if ended && !event.OutcomeUnconfirmed {
			// Native Pi measures command wall time; event arrival includes approvals
			// and buffering, so never infer this number from start/end timestamps.
			var seconds *float64
			if json.Unmarshal(structured["wall_time_seconds"], &seconds) == nil && seconds != nil && *seconds >= 0 {
				out["wallTimeSeconds"] = *seconds
			}
			// Pinned Pi uses structuredContent.exit_code; older runtimes may use
			// details.exitCode. Missing/unparseable remains absent, including success.
			for _, value := range []json.RawMessage{structured["exit_code"], details["exitCode"]} {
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
		json.Unmarshal(structured["truncated"], &truncated)
		var legacy struct {
			Truncated bool `json:"truncated"`
		}
		json.Unmarshal(details["truncation"], &legacy)
		out["outputTruncated"] = truncated || legacy.Truncated || strings.HasSuffix(summary, "\n[bounded]")
	}
	encoded, _ := json.Marshal(out)
	// JSON escaping can multiply byte sizes. Re-encode with smaller text fields,
	// retaining call identity, status, numeric metadata and explicit truncation.
	if shell && len(encoded) > 8192 {
		if cmd := args["command"]; len(cmd) > 1024 {
			args["command"] = store.BoundText(cmd, 1024)
			out["commandTruncated"] = true
		}
		if len(summary) > 2048 {
			summary = store.BoundText(summary, 2048)
			out["summary"] = summary
			out["outputTruncated"] = true
		}
		encoded, _ = json.Marshal(out)
	}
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

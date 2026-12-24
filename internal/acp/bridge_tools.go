package acp

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/sshmcp"
)

// ACP tool calls become Pi-shaped tool_execution_start/end events: the same
// stream, activity names and evidence path as a Pi Bot's tools.

type toolState struct {
	name       string
	args       map[string]string
	ended      bool
	superseded bool        // model resumed or permission cancelled; do not pause stall clock
	reported   *toolReport // agy's terminal update, held while its exit code is read
	changed    []string    // completed native diff paths only; never include text
}

type toolReport struct {
	failed bool
	text   string
}

type acpToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Locations  []struct {
		Path string `json:"path"`
	} `json:"locations"`
	Content []struct {
		Type    string  `json:"type"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText *string `json:"newText"`
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"content"`
}

// toolName maps an ACP tool call to the activity name the UI labels. agy
// titles MCP calls "Run mcp_<server>_<tool>"; web search shares kind "search"
// with local grep but has no path; URL reading has a url argument.
func toolName(t acpToolCall) string {
	if strings.TrimPrefix(t.Title, "Run ") == "mcp_"+sshmcp.HostShellServerName+"_HostShell" {
		return "host_shell"
	}
	if name, ok := strings.CutPrefix(t.Title, "Run mcp_"); ok {
		if tool := memberToolName("mcp_" + name); tool != "" {
			return tool
		}
		if tool := coordinatorToolName("mcp_" + name); tool != "" {
			return tool
		}
		if strings.HasPrefix(name, "botsteam-headless-chrome_") {
			return "headless_browser"
		}
		// The Browser panel endpoint keeps Pi's tool names, so the activity row,
		// its result privacy and the "view in panel" action match a Pi Bot's.
		if tool, ok := strings.CutPrefix(name, sshmcp.BrowserServerName+"_"); ok && sshmcp.BrowserTool(tool) {
			return tool
		}
		if tool := workspaceToolName("mcp_" + name); tool != "" {
			switch tool {
			case "ssh_list":
				return "ls"
			case "ssh_command":
				return "bash"
			default:
				return strings.TrimPrefix(tool, "ssh_")
			}
		}
	}
	switch t.Kind {
	case "read":
		return "read"
	case "edit", "delete", "move":
		return "edit"
	case "search":
		if len(t.Locations) == 0 && inputString(t.RawInput, "SearchPath", "SearchDirectory", "DirectoryPath", "path", "Path") == "" {
			return "web_search"
		}
		return "grep"
	case "execute":
		return "bash"
	case "fetch":
		return "web_fetch"
	}
	if inputString(t.RawInput, "url", "Url", "URL") != "" {
		return "web_fetch"
	}
	return "antigravity"
}

func inputString(raw json.RawMessage, keys ...string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// browserToolArgs keeps only display-safe Browser arguments: the action, a
// project path, and a page address without query or fragment (they may carry
// tokens). Typed text, expressions and CDP params are never recorded.
func (b *bridge) browserToolArgs(raw json.RawMessage) map[string]string {
	args := map[string]string{}
	if action := inputString(raw, "action"); action != "" {
		args["action"] = bound(action, 32)
	}
	if u, err := url.Parse(inputString(raw, "url")); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		args["url"] = bound(u.Scheme+"://"+u.Host+u.EscapedPath(), 512)
	}
	if path := inputString(raw, "path"); path != "" {
		args["path"] = bound(b.relative(path), 1024)
	}
	return args
}

func (b *bridge) toolArgs(t acpToolCall) map[string]string {
	if name := toolName(t); name == "host_shell" {
		args := map[string]string{}
		if cmd := inputString(t.RawInput, "command"); cmd != "" {
			args["command"] = bound(cmd, 4096)
		}
		if path := inputString(t.RawInput, "cwd", "path"); path != "" {
			args["path"] = b.relative(path)
		}
		return args
	} else if sshmcp.BrowserTool(name) {
		return b.browserToolArgs(t.RawInput)
	}
	args := map[string]string{}
	if len(t.Locations) > 0 && t.Locations[0].Path != "" {
		args["path"] = b.relative(t.Locations[0].Path)
	}
	if cmd := inputString(t.RawInput, "command", "CommandLine", "commandLine", "cmd"); cmd != "" {
		args["command"] = bound(cmd, 4096)
	}
	if args["path"] == "" {
		if p := inputString(t.RawInput, "path", "file_path", "filePath", "AbsolutePath", "TargetFile"); p != "" {
			args["path"] = b.relative(p)
		}
	}
	if q := inputString(t.RawInput, "pattern", "query", "Query", "url", "Url"); q != "" {
		args["pattern"] = bound(q, 512)
	}
	if len(args) == 0 && t.Title != "" && toolName(t) != "bash" { // a display title is not the executed command
		args["command"] = bound(t.Title, 512)
	}
	return args
}

func (b *bridge) relative(path string) string {
	if filepath.IsAbs(path) {
		if rel, err := filepath.Rel(b.cfg.WorkDir, path); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
	}
	return path
}

func (b *bridge) tool(first bool, t acpToolCall) {
	b.toolMu.Lock()
	defer b.toolMu.Unlock()
	b.mu.Lock()
	st := b.tools[t.ToolCallID]
	isNew := st == nil
	if isNew {
		st = &toolState{name: toolName(t), args: b.toolArgs(t)}
		b.tools[t.ToolCallID] = st
	} else if st.name == "antigravity" {
		st.name = toolName(t)
	}
	ended := st.ended
	if !ended {
		st.superseded = false
		b.lastProgress = time.Now()
	}
	b.mu.Unlock()
	if isNew {
		b.closeMessage()
		b.emit(map[string]any{"type": "tool_execution_start", "toolCallId": t.ToolCallID, "toolName": st.name, "args": st.args})
	}
	if ended || (t.Status != "completed" && t.Status != "failed") {
		return
	}
	var out strings.Builder
	seenDiff := map[string]bool{}
	diffBytes := 0
	for _, c := range t.Content {
		switch {
		case c.Type == "content" && c.Content.Type == "text":
			out.WriteString(c.Content.Text)
		case c.Type == "diff":
			out.WriteString("Edited " + b.relative(c.Path) + "\n")
			if t.Status != "completed" || st.name != "edit" || b.cfg.ACPRemoteSocket != "" || b.cfg.ACPFileDiff == nil || c.Path == "" || c.NewText == nil || seenDiff[c.Path] || len(st.changed) >= 8 {
				continue
			}
			old := ""
			if c.OldText != nil {
				old = *c.OldText
			}
			diffBytes += len(old) + len(*c.NewText)
			if diffBytes > 1<<20 {
				continue
			}
			seenDiff[c.Path] = true
			if path := b.cfg.ACPFileDiff(c.Path, old, *c.NewText, c.OldText != nil); path != "" {
				st.changed = append(st.changed, path)
			}
		}
	}
	failed, text := t.Status == "failed", bound(out.String(), 8192)
	if st.name == "bash" && b.readsCommandReceipts() {
		// agy's update carries no exit code; its step record does. Keep the
		// reported outcome until reconcileCommands reads it or the turn ends.
		b.mu.Lock()
		st.reported = &toolReport{failed: failed, text: text}
		b.mu.Unlock()
		return
	}
	b.settleToolLocked(t.ToolCallID, failed, text, nil, false)
}

// readsCommandReceipts: exit codes are read only for local agy runs of the
// one version whose step record format is known (command_receipts.go).
func (b *bridge) readsCommandReceipts() bool {
	return b.cfg.ACPRemoteSocket == "" && b.proc != nil && b.proc.version == commandReceiptVersion
}

func (b *bridge) finishTool(id string, failed bool, text string) {
	b.settleTool(id, failed, text, nil, false)
}

func (b *bridge) settleTool(id string, failed bool, text string, code *int, unconfirmed bool) {
	b.toolMu.Lock()
	defer b.toolMu.Unlock()
	b.settleToolLocked(id, failed, text, code, unconfirmed)
}

func (b *bridge) settleToolLocked(id string, failed bool, text string, code *int, unconfirmed bool) {
	b.mu.Lock()
	st := b.tools[id]
	if st == nil || st.ended {
		b.mu.Unlock()
		return
	}
	st.ended = true
	b.lastProgress = time.Now()
	b.mu.Unlock()
	result := map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": failed}
	if code != nil {
		result["structuredContent"] = map[string]int{"exit_code": *code}
	}
	data := map[string]any{"type": "tool_execution_end", "toolCallId": id, "toolName": st.name, "args": st.args, "isError": failed,
		"outcomeUnconfirmed": unconfirmed, "result": result}
	if len(st.changed) > 0 && !failed && !unconfirmed {
		data["changedPaths"] = st.changed
	}
	b.emit(data)
}

// endTools closes tool calls still open at turn end. A call agy reported
// finished keeps that outcome (without an exit code); a call it never
// reported (e.g. cancelled) is closed as unconfirmed.
func (b *bridge) endTools() {
	type open struct {
		id     string
		report *toolReport
	}
	b.mu.Lock()
	var list []open
	for id, st := range b.tools {
		if !st.ended {
			list = append(list, open{id, st.reported})
		}
	}
	b.mu.Unlock()
	for _, o := range list {
		if o.report != nil {
			b.settleTool(o.id, o.report.failed, o.report.text, nil, false)
		} else {
			b.settleTool(o.id, false, "", nil, true)
		}
	}
}

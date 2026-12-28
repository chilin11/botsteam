package acp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/acp/activity"
	"botsteam/internal/sshmcp"
)

// ACP tool calls become Pi-shaped tool_execution_start/end events: the same
// stream, activity names and evidence path as a Pi Bot's tools.

type toolState struct {
	mcp            mcpIdentity
	pendingBrowser map[string]string
	pendingHost    map[string]string
	name           string
	args           map[string]string
	started        bool
	ended          bool
	superseded     bool        // model resumed or permission cancelled; do not pause stall clock
	reported       *toolReport // agy's terminal update, held while its exit code is read
	changed        []string    // completed native diff paths only; never include text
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

// agy sends either a direct mcp_<server>_<tool> title or a lazy
// call_mcp_tool envelope. Updates may supply identity and arguments separately.
type mcpIdentity struct {
	present, eager, conflict bool
	server, tool             string
}

func (m *mcpIdentity) merge(field *string, value string) {
	m.present = true
	if value == "" || (*field != "" && *field != value) {
		m.conflict = true
		return
	}
	*field = value
}

func normalizeTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if len(title) >= 4 && strings.EqualFold(title[:3], "run") && (title[3] == ' ' || title[3] == '\t') {
		title = strings.TrimSpace(title[4:])
	}
	return title
}

func isLazyMCPTitle(title string) bool {
	lower := strings.ToLower(title)
	return lower == "call_mcp_tool" || strings.HasPrefix(lower, "call_mcp_tool ") || strings.HasPrefix(lower, "call_mcp_tool(") || strings.HasPrefix(lower, "call_mcp_tool:")
}

func (m *mcpIdentity) update(t acpToolCall) json.RawMessage {
	title := normalizeTitle(t.Title)
	if direct, ok := strings.CutPrefix(title, "mcp_"); ok {
		server, tool, _ := strings.Cut(direct, "_")
		m.merge(&m.server, server)
		m.merge(&m.tool, tool)
		m.eager = true
		return t.RawInput // ordinary tool arguments, never a second envelope
	}
	if isLazyMCPTitle(title) {
		m.present = true
	} else if m.eager {
		return t.RawInput
	} else if !m.present && title != "" {
		return t.RawInput // non-empty native title: never reinterpret ordinary args as a lazy MCP envelope
	}
	// Read every occurrence, including duplicate JSON keys and spelling aliases.
	dec := json.NewDecoder(bytes.NewReader(t.RawInput))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return t.RawInput
	}
	var args json.RawMessage
	for dec.More() {
		key, err := dec.Token()
		var raw json.RawMessage
		if err != nil || dec.Decode(&raw) != nil {
			m.present, m.conflict = true, true
			return nil
		}
		field := strings.ToLower(strings.ReplaceAll(key.(string), "_", ""))
		switch field {
		case "servername", "toolname":
			var value string
			_ = json.Unmarshal(raw, &value)
			if field == "servername" {
				m.merge(&m.server, value)
			} else {
				m.merge(&m.tool, value)
			}
		case "arguments", "args", "toolarguments", "toolargs", "input", "toolinput", "parameters", "toolparameters":
			if args != nil && !bytes.Equal(args, raw) {
				m.conflict = true
			}
			args = raw
		}
	}
	if m.present && len(args) > 0 {
		var encoded string
		if args[0] == '"' && json.Unmarshal(args, &encoded) == nil {
			return json.RawMessage(encoded)
		}
		return args
	}
	return t.RawInput
}

func (m mcpIdentity) name() string {
	if m.conflict || m.tool == "" {
		return "antigravity"
	}
	switch m.server {
	case sshmcp.HostShellServerName:
		if m.tool == "HostShell" {
			return "host_shell"
		}
	case headlessName:
		return "headless_browser"
	case sshmcp.BrowserServerName:
		if sshmcp.BrowserTool(m.tool) {
			return m.tool
		}
	case sshmcp.MemberServerName:
		if sshmcp.MemberTool(m.tool) {
			return m.tool
		}
	case sshmcp.CoordinatorServerName:
		if sshmcp.CoordinatorTool(m.tool) {
			return m.tool
		}
	case sshServerName:
		if sshmcp.WorkspaceTool(m.tool) {
			switch m.tool {
			case "ssh_list":
				return "ls"
			case "ssh_command":
				return "bash"
			default:
				return strings.TrimPrefix(m.tool, "ssh_")
			}
		}
	}
	return "antigravity"
}

func toolName(t acpToolCall) string {
	var m mcpIdentity
	m.update(t)
	if m.present {
		return m.name()
	}
	return nativeToolName(t)
}

func nativeToolName(t acpToolCall) string {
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
	if action := activity.BrowserAction(inputString(raw, "action")); action != "" {
		args["action"] = action
	}
	if address := activity.BrowserURL(inputString(raw, "url")); address != "" {
		args["url"] = bound(address, 512)
	}
	if path := activity.PreviewFile(b.relative(inputString(raw, "path"))); path != "" {
		args["path"] = bound(path, 1024)
	}
	return args
}

func (b *bridge) toolArgs(t acpToolCall) map[string]string {
	var st toolState
	b.updateToolIdentity(&st, t)
	return st.args
}

func (b *bridge) updateToolIdentity(st *toolState, t acpToolCall) {
	wasMCP := st.mcp.present
	t.RawInput = st.mcp.update(t)
	if !wasMCP && st.mcp.present {
		st.args = nil // native and MCP projections may share the same display name
	}
	if st.mcp.conflict && st.mcp.present {
		st.name, st.args = "antigravity", map[string]string{}
		st.pendingBrowser, st.pendingHost = nil, nil
		return
	}
	name := st.name
	if st.mcp.present {
		name = st.mcp.name()
	} else if name == "" || name == "antigravity" {
		name = nativeToolName(t)
	}
	// Keep only display projections when a lazy argument block precedes its
	// identity. Never retain raw input (typed text, scripts, CDP params).
	if name == "antigravity" && st.mcp.present && len(t.RawInput) > 0 {
		if args := b.browserToolArgs(t.RawInput); len(args) > 0 {
			st.pendingBrowser = args
		}
		if args := b.displayArgs("host_shell", true, t); len(args) > 0 {
			st.pendingHost = args
		}
	}
	if name != st.name || st.args == nil || len(t.RawInput) > 0 {
		args := b.displayArgs(name, st.mcp.present, t)
		if name != "antigravity" {
			if len(args) == 0 {
				switch {
				case (sshmcp.BrowserTool(name) || name == "headless_browser") && st.pendingBrowser != nil:
					args = st.pendingBrowser
				case name == "host_shell" && st.pendingHost != nil:
					args = st.pendingHost
				}
			}
			st.pendingBrowser, st.pendingHost = nil, nil
		}
		if name != st.name || st.args == nil {
			st.args = args
		} else if len(args) > 0 {
			for k, v := range args {
				if v != "" {
					st.args[k] = v
				}
			}
		}
	}
	switch name {
	case "BrowserPreview":
		delete(st.args, "url")
		delete(st.args, "action")
	case "Browser", "headless_browser":
		delete(st.args, "path")
	}
	st.name = name
}

func (b *bridge) displayArgs(name string, mcp bool, t acpToolCall) map[string]string {
	if name == "host_shell" {
		args := map[string]string{}
		if cmd := inputString(t.RawInput, "command"); cmd != "" {
			args["command"] = bound(cmd, 4096)
		}
		if path := inputString(t.RawInput, "cwd", "path"); path != "" {
			args["path"] = b.relative(path)
		}
		return args
	} else if sshmcp.BrowserTool(name) || name == "headless_browser" {
		return b.browserToolArgs(t.RawInput)
	}
	args := map[string]string{}
	if mcp && (name == "antigravity" || strings.HasPrefix(name, "memory_")) {
		return args
	}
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
	if q := inputString(t.RawInput, "pattern", "query", "Query", "url", "Url"); q != "" && name != "bash" && name != "antigravity" {
		if sanitized := activity.BrowserURL(q); sanitized != "" {
			q = sanitized
		}
		args["pattern"] = bound(q, 512)
	}
	if len(args) == 0 && t.Title != "" && !mcp && name != "bash" { // a display title is not the executed command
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
		st = &toolState{}
		b.tools[t.ToolCallID] = st
	}
	ended := st.ended
	if !ended {
		b.updateToolIdentity(st, t)
		st.superseded = false
		b.lastProgress = time.Now()
	}
	b.mu.Unlock()
	if isNew {
		b.closeMessage()
		// Defer tool_execution_start until settlement so split frames that
		// later reveal MCP identity or updated args never leave mismatched or
		// unredacted start records in SSE/SQLite or command evidence.
	}
	if ended {
		return
	}
	if t.Status != "completed" && t.Status != "failed" {
		return
	}
	if st.mcp.present && st.reported != nil {
		b.settleToolLocked(t.ToolCallID, st.reported.failed || t.Status == "failed", st.reported.text, nil, false)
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
	if st.nativeCommand() && b.readsCommandReceipts() {
		// agy's update carries no exit code; its step record does. Keep the
		// reported outcome until reconcileCommands reads it or the turn ends.
		b.mu.Lock()
		st.reported = &toolReport{failed: failed, text: text}
		b.mu.Unlock()
		return
	}
	b.settleToolLocked(t.ToolCallID, failed, text, nil, false)
}

func (st *toolState) nativeCommand() bool { return st.name == "bash" && !st.mcp.present }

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

func (b *bridge) startToolLocked(id string, st *toolState) {
	st.started = true
	b.emit(map[string]any{"type": "tool_execution_start", "toolCallId": id, "toolName": st.name, "args": st.args})
}

func (b *bridge) settleToolLocked(id string, failed bool, text string, code *int, unconfirmed bool) {
	b.mu.Lock()
	st := b.tools[id]
	if st == nil || st.ended || (code != nil && !st.nativeCommand()) {
		b.mu.Unlock()
		return
	}
	if st.nativeCommand() && code == nil && st.args["command"] == "" {
		st.name = "antigravity"
	}
	if st.name == "antigravity" {
		st.args = map[string]string{}
	}
	st.ended = true
	st.pendingBrowser, st.pendingHost = nil, nil
	b.lastProgress = time.Now()
	b.mu.Unlock()
	if !st.started {
		b.startToolLocked(id, st)
	}
	if st.name == "antigravity" || sshmcp.BrowserTool(st.name) || st.name == "headless_browser" {
		text = ""
	}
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

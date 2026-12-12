package sshmcp

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

const (
	maxFileBytes      = 512 << 10
	maxCommandBytes   = 64 << 10
	maxCommandSeconds = 21600
	maxPatternBytes   = 1000
)

// Request contains the possible validated tool arguments. Only fields present
// in the selected tool's schema are forwarded; authority never comes from here.
// The Host callback receives the tool name separately from the arguments.
type Request struct {
	Path            string `json:"path,omitempty"`
	Content         string `json:"content,omitempty"`
	ExpectedVersion string `json:"expected_version,omitempty"`
	Command         string `json:"command,omitempty"`
	Timeout         int    `json:"timeout,omitempty"`
	Sudo            bool   `json:"sudo,omitempty"`
	Pattern         string `json:"pattern,omitempty"`
	Literal         bool   `json:"literal,omitempty"`
}

type workspaceAccess uint8

const (
	fileRead workspaceAccess = iota + 1
	fileWrite
	shellAccess
)

type toolSpec struct {
	name, description  string
	access             workspaceAccess
	required, optional []string
}

var toolSpecs = []toolSpec{
	{"ssh_list", "List an authorized workspace directory.", fileRead, nil, []string{"path"}},
	{"ssh_read", "Read a workspace text file, including its version for subsequent edits.", fileRead, []string{"path"}, nil},
	{"ssh_grep", "Search text in authorized workspace files.", fileRead, []string{"pattern"}, []string{"path", "literal"}},
	{"ssh_find", "Find authorized workspace paths matching a glob.", fileRead, []string{"pattern"}, []string{"path"}},
	{"ssh_write", "Write the complete file with a version precondition; use 'missing' to create.", fileWrite, []string{"path", "content", "expected_version"}, nil},
	{"ssh_edit", "Replace the complete file with a version precondition.", fileWrite, []string{"path", "content", "expected_version"}, nil},
	{"ssh_command", "Request a remote command under this Run's existing shell and sudo permissions. Long output keeps the beginning and end within 128 KiB, with omitted_bytes counting the gap. Older helpers may return only a truncated prefix without a count. Never put credentials in commands; use the managed sudo prompt.", shellAccess, []string{"command"}, []string{"timeout", "sudo"}},
}

// Allow mirrors the Run's role tool groups: files covers list/read/search/
// write/edit, shell covers ssh_command. ReadOnly further restricts the run to
// read-only workspace tools. Disabled tools are neither listed nor callable,
// so the model never sees a tool its role or task cannot use.
type Allow struct{ Files, Shell, ReadOnly bool }

// WorkspaceToolNames is the workspace catalog, not a grant for a Run.
func WorkspaceToolNames() []string {
	names := make([]string, len(toolSpecs))
	for i, spec := range toolSpecs {
		names[i] = spec.name
	}
	return names
}

func workspaceSpec(name string) (toolSpec, bool) {
	for _, spec := range toolSpecs {
		if spec.name == name {
			return spec, true
		}
	}
	return toolSpec{}, false
}

func WorkspaceTool(name string) bool {
	_, ok := workspaceSpec(name)
	return ok
}

func (a Allow) permits(name string) bool {
	spec, _ := workspaceSpec(name)
	switch spec.access {
	case fileRead:
		return a.Files
	case fileWrite:
		return a.Files && !a.ReadOnly
	case shellAccess:
		return a.Shell && !a.ReadOnly
	default:
		return false
	}
}

func advertisedTools(allow Allow) []object {
	tools := make([]object, 0, len(toolSpecs))
	for _, s := range toolSpecs {
		if !allow.permits(s.name) {
			continue
		}
		props := object{}
		for _, key := range slices.Concat(s.required, s.optional) {
			field := object{"type": "string"}
			switch key {
			case "path":
				field["description"] = "Relative workspace path."
				if slices.Contains(s.optional, key) {
					field["default"] = "."
				}
			case "content":
				field["description"] = "Complete UTF-8 text (at most 512 KiB)."
			case "expected_version":
				field["description"] = "Version returned by ssh_read, or 'missing' to create."
			case "timeout":
				field = object{"type": "integer", "minimum": 1, "maximum": maxCommandSeconds, "description": "Command timeout in seconds."}
			case "sudo", "literal":
				field = object{"type": "boolean"}
			}
			props[key] = field
		}
		schema := object{"type": "object", "properties": props, "additionalProperties": false}
		if len(s.required) > 0 {
			schema["required"] = s.required
		}
		tools = append(tools, object{"name": s.name, "_meta": object{"antigravity/alwaysLoad": true}, "description": s.description, "inputSchema": schema, "annotations": object{"readOnlyHint": s.access == fileRead}})
	}
	return tools
}

func validVersion(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func arguments(name string, raw json.RawMessage) (json.RawMessage, string) {
	if s, ok := workspaceSpec(name); ok {
		return s.validate(raw)
	}
	return nil, "Unknown workspace tool"
}

func (s toolSpec) validate(raw json.RawMessage) (json.RawMessage, string) {
	if raw == nil {
		raw = json.RawMessage(`{}`)
	}
	fields, ok := objectFields(raw, slices.Concat(s.required, s.optional)...)
	if !ok {
		return nil, "Invalid or duplicate tool argument"
	}
	for _, key := range s.required {
		if fields[key] == nil {
			return nil, "Missing required tool argument: " + key
		}
	}
	var req Request
	for key, v := range fields { // Unmarshal accepts JSON null for Go scalars; reject it explicitly.
		if string(v) == "null" {
			return nil, "Null tool argument: " + key
		}
	}
	if json.Unmarshal(raw, &req) != nil {
		return nil, "Wrong tool argument type"
	}
	if slices.Contains(s.required, "path") || slices.Contains(s.optional, "path") {
		if fields["path"] == nil {
			req.Path = "."
			fields["path"] = json.RawMessage(`"."`)
			raw, _ = json.Marshal(fields)
		}
		if !AllowedPath(req.Path) || (slices.Contains(s.required, "path") && req.Path == ".") {
			return nil, "Expected an allowed relative workspace path"
		}
	}
	switch s.name {
	case "ssh_write", "ssh_edit":
		if !validVersion(req.ExpectedVersion) {
			return nil, "Expected a file version or 'missing'"
		}
		if len(req.Content) > maxFileBytes || strings.ContainsRune(req.Content, 0) {
			return nil, "Invalid text or content exceeds 512 KiB"
		}
	case "ssh_grep", "ssh_find":
		if req.Pattern == "" || len(req.Pattern) > maxPatternBytes || strings.ContainsRune(req.Pattern, 0) {
			return nil, "Expected a pattern of 1–1000 bytes"
		}
	case "ssh_command":
		if strings.TrimSpace(req.Command) == "" || len(req.Command) > maxCommandBytes || strings.ContainsRune(req.Command, 0) {
			return nil, "Invalid command or command exceeds 64 KiB"
		}
		if fields["timeout"] != nil && (req.Timeout < 1 || req.Timeout > maxCommandSeconds) {
			return nil, "Command timeout must be 1–21600 seconds"
		}
	}
	return raw, ""
}

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"botsteam/internal/runlog"
)

type argumentFailure struct {
	Code   string   `json:"code"`
	Fields []string `json:"fields,omitempty"`
}

func writeArgumentFailure(w http.ResponseWriter, failure *argumentFailure) {
	writeJSON(w, 400, struct {
		Error string `json:"error"`
		*argumentFailure
	}{"invalid_arguments", failure})
}

// Check the original JSON, since decoding into a map or Go struct discards
// duplicate keys. Include nested dictionaries supplied to other tool owners.
func checkArgumentJSON(raw []byte, envelope bool) *argumentFailure {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var scan func(int) *argumentFailure
	scan = func(depth int) *argumentFailure {
		if depth > 64 {
			return &argumentFailure{Code: "invalid_type"}
		}
		token, err := d.Token()
		if err != nil {
			return &argumentFailure{Code: "invalid_json"}
		}
		switch token {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok {
					return &argumentFailure{Code: "invalid_json"}
				}
				// Go decodes the request envelope's struct fields case-insensitively.
				if envelope && depth == 0 {
					name = strings.ToLower(name)
				}
				if seen[name] {
					return &argumentFailure{Code: "duplicate_key"}
				}
				seen[name] = true
				if f := scan(depth + 1); f != nil {
					return f
				}
			}
		case json.Delim('['):
			for d.More() {
				if f := scan(depth + 1); f != nil {
					return f
				}
			}
		default:
			return nil
		}
		if _, err = d.Token(); err != nil {
			return &argumentFailure{Code: "invalid_json"}
		}
		return nil
	}
	if f := scan(0); f != nil {
		return f
	}
	if _, err := d.Token(); err != io.EOF {
		return &argumentFailure{Code: "invalid_json"}
	}
	return nil
}

// decodeToolEnvelope preserves the body limit applied by the runtime bridge.
func decodeToolEnvelope(w http.ResponseWriter, r *http.Request, dest any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, requestBodyLimit(r)))
	if err != nil {
		writeArgumentFailure(w, &argumentFailure{Code: "invalid_json"})
		return false
	}
	if f := checkArgumentJSON(raw, true); f != nil {
		writeArgumentFailure(w, f)
		return false
	}
	if catalog, ok := r.Context().Value(remotePiCatalogKey{}).([]string); ok {
		var req struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &req) != nil || !slices.Contains(catalog, req.Name) {
			writeError(w, 403, "tool unavailable for SSH")
			return false
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil {
		writeArgumentFailure(w, &argumentFailure{Code: "invalid_envelope"})
		return false
	}
	return true
}

type aliasField struct {
	canonical string
	kind      byte // s = string, b = boolean, i = integer
	aliases   []string
}

var filePathField = aliasField{"path", 's', []string{"file_path", "filePath"}}
var versionField = aliasField{"expected_version", 's', []string{"expectedVersion"}}
var editFields = []aliasField{
	{"oldText", 's', []string{"old_text"}},
	{"newText", 's', []string{"new_text"}},
}

// Only these tool-specific aliases are accepted. In particular grep.pattern
// and grep.glob have different meanings and are never merged.
var toolAliasFields = map[string][]aliasField{
	"read":           {filePathField, {"offset", 'i', nil}, {"limit", 'i', nil}},
	"write":          {filePathField, versionField, {"content", 's', nil}},
	"edit":           {filePathField, versionField, {"content", 's', nil}},
	"grep":           {filePathField, {"pattern", 's', nil}, {"glob", 's', nil}, {"ignore_case", 'b', []string{"ignoreCase"}}, {"literal", 'b', nil}, {"context", 'i', nil}, {"limit", 'i', nil}},
	"find":           {filePathField, {"pattern", 's', []string{"glob"}}, {"limit", 'i', nil}},
	"ls":             {filePathField},
	"preview_file":   {filePathField},
	"BrowserPreview": {filePathField},
	"bash":           {{"command", 's', []string{"cmd"}}, {"timeout", 'i', []string{"timeout_seconds"}}, {"sudo", 'b', nil}},
	"powershell":     {{"command", 's', []string{"cmd"}}, {"timeout", 'i', []string{"timeout_seconds"}}},
}

func argumentScalar(raw json.RawMessage, kind byte) (any, bool) {
	if bytes.Equal(raw, []byte("null")) {
		return nil, false
	}
	switch kind {
	case 's':
		var s string
		err := json.Unmarshal(raw, &s)
		return s, err == nil
	case 'b':
		var b bool
		err := json.Unmarshal(raw, &b)
		return b, err == nil
	case 'i':
		var n int
		err := json.Unmarshal(raw, &n)
		return n, err == nil
	default:
		return nil, false
	}
}

func mergeArgumentAliases(args map[string]json.RawMessage, fields []aliasField, allowed map[string]bool) *argumentFailure {
	for _, group := range fields {
		var first string
		var firstValue any
		for _, name := range append([]string{group.canonical}, group.aliases...) {
			allowed[name] = true
			raw, exists := args[name]
			if !exists {
				continue
			}
			value, valid := argumentScalar(raw, group.kind)
			if !valid {
				return &argumentFailure{Code: "invalid_type", Fields: []string{name}}
			}
			if first == "" {
				first, firstValue = name, value
				args[group.canonical] = raw
			} else if value != firstValue {
				return &argumentFailure{Code: "alias_conflict", Fields: []string{first, name}}
			}
			if name != group.canonical {
				delete(args, name)
			}
		}
	}
	return nil
}

func normalizeToolArguments(name string, raw json.RawMessage) (json.RawMessage, *argumentFailure) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) != nil || args == nil {
		return nil, &argumentFailure{Code: "invalid_type"}
	}
	fields, declared := toolAliasFields[name]
	if !declared {
		return raw, nil
	} // foreign/plugin schemas own their names
	allowed := map[string]bool{}
	if f := mergeArgumentAliases(args, fields, allowed); f != nil {
		return nil, f
	}
	if name == "write" || name == "edit" {
		allowed["changes"] = true
	} // legacy, ignored receipt metadata; never trusted
	if name == "edit" {
		allowed["edits"] = true
		if f := normalizeEditArguments(args, allowed); f != nil {
			return nil, f
		}
	}
	for key := range args {
		if !allowed[key] {
			return nil, &argumentFailure{Code: "unknown_field"}
		}
	}
	value, _ := json.Marshal(args)
	return value, nil
}

func normalizeEditArguments(args map[string]json.RawMessage, allowed map[string]bool) *argumentFailure {
	if f := mergeArgumentAliases(args, editFields, allowed); f != nil {
		return f
	}
	var edits []map[string]json.RawMessage
	if raw, present := args["edits"]; present {
		if json.Unmarshal(raw, &edits) != nil || edits == nil {
			return &argumentFailure{Code: "invalid_type", Fields: []string{"edits"}}
		}
		for _, edit := range edits {
			known := map[string]bool{}
			if f := mergeArgumentAliases(edit, editFields, known); f != nil {
				return f
			}
			if edit["oldText"] == nil || edit["newText"] == nil || len(edit) != 2 {
				return &argumentFailure{Code: "invalid_type", Fields: []string{"edits"}}
			}
		}
	}
	old, newText := args["oldText"], args["newText"]
	if old != nil || newText != nil {
		if old == nil || newText == nil {
			return &argumentFailure{Code: "invalid_type", Fields: []string{"oldText", "newText"}}
		}
		if edits == nil {
			edits = []map[string]json.RawMessage{{"oldText": old, "newText": newText}}
		} else {
			var a, b, c, d string
			_ = json.Unmarshal(old, &a)
			_ = json.Unmarshal(newText, &b)
			if len(edits) == 1 {
				_ = json.Unmarshal(edits[0]["oldText"], &c)
				_ = json.Unmarshal(edits[0]["newText"], &d)
			}
			if len(edits) != 1 || a != c || b != d {
				return &argumentFailure{Code: "alias_conflict", Fields: []string{"edits", "oldText", "newText"}}
			}
		}
		delete(args, "oldText")
		delete(args, "newText")
	}
	if edits != nil {
		args["edits"], _ = json.Marshal(edits)
	}
	return nil
}

// Only the authenticated log endpoint may resolve a log reference. Check
// canonical aliases before any local or remote path cleaning or lease request.
func reservedLogPath(name string, raw json.RawMessage) bool {
	switch name {
	case "read", "write", "edit", "find", "ls", "grep", "repo_map", "preview_file", "BrowserPreview", "code_query":
		var args struct {
			Path string `json:"path"`
			File string `json:"file"`
		}
		if json.Unmarshal(raw, &args) == nil {
			return strings.HasPrefix(args.Path, runlog.Prefix) || strings.HasPrefix(args.File, runlog.Prefix)
		}
	}
	return false
}

func normalizeToolRequest(w http.ResponseWriter, name string, raw *json.RawMessage) bool {
	out, f := normalizeToolArguments(name, *raw)
	if f != nil {
		writeArgumentFailure(w, f)
		return false
	}
	if reservedLogPath(name, out) {
		writeError(w, 403, "use run-log with read or grep")
		return false
	}
	*raw = out
	return true
}

// Pi's native read understands filename conveniences beyond Go's path parser.
// Do not authorize a different spelling (e.g. @path, file:// or private HOME).
func exactNativeFilePath(raw json.RawMessage) error {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &args) != nil || args.Path == "" {
		return errors.New("an exact project file path is required")
	}
	p := args.Path
	if strings.HasPrefix(p, "@") || strings.HasPrefix(p, "~") || strings.HasPrefix(p, "file://") || (filepath.Separator == '\\' && (strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`))) || strings.ContainsFunc(p, func(r rune) bool {
		return r == '\u00a0' || r >= '\u2000' && r <= '\u200a' || r == '\u202f' || r == '\u205f' || r == '\u3000'
	}) {
		return errors.New("use the exact project-relative or absolute file path")
	}
	return nil
}

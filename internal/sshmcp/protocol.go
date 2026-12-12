package sshmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"
)

type object = map[string]any
type toolCall func(context.Context, string, json.RawMessage) (any, error)

type toolCatalog interface {
	serverName() string
	tools() any
	invoke(context.Context, json.RawMessage, string, json.RawMessage, toolCall) []byte
}

func (Allow) serverName() string { return "botsteam-ssh-workspace" }
func (a Allow) tools() any       { return advertisedTools(a) }

// Failure is a fixed, model-safe failure class. The callback returns one so
// the model can react (re-read, stop retrying) without seeing raw host text.
type Failure int

const (
	FailConflict Failure = iota + 1
	FailVersionRequired
	FailNotFound
	FailDenied
	FailClaimed
	FailProtected
	FailOffline
	FailSessionClosed
)

func (f Failure) Error() string { return f.message() }
func (f Failure) message() string {
	switch f {
	case FailConflict:
		return "Version conflict: the file changed. Call ssh_read again and retry with the new version."
	case FailVersionRequired:
		return "expected_version required: call ssh_read first, or use 'missing' to create a new file."
	case FailNotFound:
		return "Path not found."
	case FailDenied:
		return "Permission denied by the user or the role policy. Do not repeat the same call."
	case FailClaimed:
		return "A teammate running in parallel owns this file. Do not edit it or work around this with ssh_command; continue with your own files and report the needed change."
	case FailProtected:
		return "Path is protected, outside the workspace, or not accessible to the SSH user."
	case FailOffline:
		return "The SSH host is unavailable. Do not retry in a loop; report it to the user."
	case FailSessionClosed:
		return "This Run's SSH tool session was closed after an interrupted call. Finish this turn; a new turn starts a fresh session."
	}
	return "Workspace tool failed"
}

// IDs are unique per MCP connection. Remember IDs, never arguments or results.
type requestIDs map[string]struct{}

// objectFields requires exact keys (not encoding/json's case folding), and
// rejects duplicates. In particular a second name or path is not an override.
func objectFields(raw []byte, keys ...string) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		if e != nil || !ok {
			return nil, false
		}
		valid := false
		for _, allowed := range keys {
			if allowed == key {
				valid = true
				break
			}
		}
		var v json.RawMessage
		if !valid || fields[key] != nil || d.Decode(&v) != nil {
			return nil, false
		}
		fields[key] = v
	}
	if t, e = d.Token(); e != nil || t != json.Delim('}') {
		return nil, false
	}
	_, e = d.Token()
	return fields, e == io.EOF
}

func text(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
func rpc(id json.RawMessage, key string, value any) []byte {
	b, _ := json.Marshal(object{"jsonrpc": "2.0", "id": id, key: value})
	return b
}
func rpcError(id json.RawMessage, code int, msg string) []byte {
	return rpc(id, "error", object{"code": code, "message": msg})
}
func toolResult(id json.RawMessage, failed bool, payload string) []byte {
	return rpc(id, "result", object{"isError": failed, "content": []object{{"type": "text", "text": payload}}})
}

func (seen requestIDs) dispatch(ctx context.Context, frame []byte, catalog toolCatalog, call toolCall) []byte {
	if !utf8.Valid(frame) || !json.Valid(frame) {
		return rpcError(nil, -32700, "Parse error")
	}
	req, ok := objectFields(frame, "jsonrpc", "id", "method", "params")
	id := req["id"]
	method := text(req["method"])
	if !ok || text(req["jsonrpc"]) != "2.0" || method == "" || !validID(id) {
		return rpcError(nil, -32600, "Invalid request")
	}
	if id == nil {
		return nil
	} // Never execute (or respond to) notifications.
	key := idKey(id)
	if _, used := seen[key]; used || len(seen) >= 8192 {
		return rpcError(id, -32600, "Request ID already used or session request limit reached")
	}
	seen[key] = struct{}{}
	switch method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req["params"], &p)
		switch p.Version {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			p.Version = "2025-11-25"
		}
		return rpc(id, "result", object{"protocolVersion": p.Version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": catalog.serverName(), "version": "2"}})
	case "ping":
		return rpc(id, "result", object{})
	case "tools/list":
		return rpc(id, "result", object{"tools": catalog.tools()})
	case "tools/call":
		return invoke(ctx, id, req["params"], catalog, call)
	default:
		return rpcError(id, -32601, "Method not found")
	}
}

func idKey(id json.RawMessage) string {
	if id[0] == '"' {
		return "s:" + text(id)
	}
	if string(id) == "-0" {
		return "0"
	}
	return string(id)
}

func validID(id json.RawMessage) bool {
	if id == nil {
		return true
	}
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	if id[0] == '"' {
		return true
	}
	var n int64
	return !bytes.Equal(id, []byte("null")) && json.Unmarshal(id, &n) == nil
}

func invoke(ctx context.Context, id, params json.RawMessage, catalog toolCatalog, call toolCall) []byte {
	p, ok := objectFields(params, "name", "arguments", "_meta")
	name := text(p["name"])
	if !ok {
		return toolResult(id, true, "Invalid tool parameters")
	}
	// Clients may attach their own metadata (agy sends antigravity.google/*).
	// It is never authority: host, path and Run come only from this socket.
	if meta := p["_meta"]; meta != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(meta, &fields) != nil || fields == nil || len(meta) > 8<<10 {
			return toolResult(id, true, "Invalid tool metadata")
		}
	}
	return catalog.invoke(ctx, id, name, p["arguments"], call)
}

func (allow Allow) invoke(ctx context.Context, id json.RawMessage, name string, raw json.RawMessage, call toolCall) []byte {
	if !allow.permits(name) {
		return toolResult(id, true, "Unknown workspace tool")
	}
	args, problem := arguments(name, raw)
	if problem != "" {
		return toolResult(id, true, problem)
	}
	// Reads are bounded so a hung reconnect cannot stall the turn. Mutations
	// and commands may wait on a native approval, exactly like native Pi: only
	// the Run (or peer disconnect) ends them; the command handler owns its timeout.
	if spec, ok := workspaceSpec(name); ok && spec.access == fileRead {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	if ctx.Err() != nil {
		return toolResult(id, true, "Workspace tool failed")
	}
	value, err := call(ctx, name, args)
	if err != nil || ctx.Err() != nil {
		var failure Failure
		if errors.As(err, &failure) && ctx.Err() == nil {
			return toolResult(id, true, failure.message())
		}
		return toolResult(id, true, "Workspace tool failed")
	}
	result, ok := boundedText(value)
	if !ok {
		return toolResult(id, true, "Unsupported or oversized workspace result")
	}
	if name == "ssh_read" {
		var snapshot struct {
			Content   *string `json:"content"`
			Version   string  `json:"version"`
			Truncated bool    `json:"truncated"`
		}
		if json.Unmarshal([]byte(result), &snapshot) != nil || snapshot.Content == nil || snapshot.Truncated || len(*snapshot.Content) > maxFileBytes || strings.IndexByte(*snapshot.Content, 0) >= 0 || !validVersion(snapshot.Version) || snapshot.Version == "missing" {
			return toolResult(id, true, "Read requires a complete, bounded text snapshot with content and version")
		}
	}
	failed := false
	if name == "ssh_command" {
		var command struct {
			ExitCode int `json:"exit_code"`
		}
		// Preserve the native output (including stderr) on non-zero exit.
		failed = json.Unmarshal([]byte(result), &command) == nil && command.ExitCode != 0
	}
	response := toolResult(id, failed, result)
	if len(response) > maxResponse {
		return toolResult(id, true, "Workspace result exceeds the response limit")
	}
	return response
}

// AllowedPath is the lexical policy for explicit paths. The native callback
// must apply it to enumerated paths as well, and refuse symlink escapes.
func AllowedPath(path string) bool {
	if len(path) > 4096 || strings.TrimSpace(path) != path || !fs.ValidPath(path) || strings.HasPrefix(path, "~") || strings.ContainsAny(path, "\\:") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	parent := ""
	for _, part := range strings.Split(strings.ToLower(path), "/") {
		switch part {
		case ".git", ".botsteam", ".pi", ".ssh", ".aws", ".gnupg", ".kube", ".docker", ".azure", ".config", ".netrc", ".npmrc", "id_rsa", "id_ed25519", "auth.json", "models.json", "models-store.json", "credentials", "credentials.json":
			return false
		case "botsteam":
			switch parent {
			case "application support", "share", "roaming", "local":
				return false
			}
		}
		if strings.HasPrefix(part, ".env") {
			return false
		}
		parent = part
	}
	for _, ext := range []string{".db", ".db-wal", ".db-shm", ".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(parent, ext) {
			return false
		}
	}
	return true
}

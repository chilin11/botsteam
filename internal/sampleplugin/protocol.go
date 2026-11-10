package sampleplugin

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Native serves exactly one protocol-v1 request, matching the existing host.
func Native(input io.Reader, output io.Writer, kind string) error {
	raw, err := io.ReadAll(io.LimitReader(input, MaxMessageBytes+1))
	if err != nil || len(raw) > MaxMessageBytes {
		return errors.New("native request exceeds limit")
	}
	var req struct {
		Protocol int             `json:"protocol"`
		CallID   string          `json:"call_id"`
		Tool     string          `json:"tool"`
		Args     json.RawMessage `json:"args"`
		Context  json.RawMessage `json:"context"`
	}
	if decode(raw, &req) != nil || req.Protocol != 1 || req.CallID == "" {
		return errors.New("invalid native protocol request")
	}
	tool := ""
	if kind == "text" && req.Tool == "stats" {
		tool = "text_stats"
	} else if kind == "json" && req.Tool == "format" {
		tool = "json_format"
	}
	result, callErr := Execute(tool, req.Args)
	reply := map[string]any{"protocol": 1, "call_id": req.CallID, "result": result}
	if callErr != nil {
		reply["error"] = callErr.Error()
	}
	return json.NewEncoder(output).Encode(reply)
}

func toolCatalog() []any {
	text := map[string]any{"type": "string", "description": "Literal UTF-8 text, <=64 KiB; never a file path."}
	schema := func(properties map[string]any) any {
		return map[string]any{"type": "object", "properties": properties, "required": []string{"text"}, "additionalProperties": false}
	}
	annotations := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
	return []any{
		map[string]any{"name": "text_stats", "description": "Count UTF-8 bytes, Unicode code points, whitespace-separated words and lines in literal text. No file/network access.", "inputSchema": schema(map[string]any{"text": text}), "annotations": annotations},
		map[string]any{"name": "json_format", "description": "Validate and format literal JSON; preserves number spelling and key order. No file/network access.", "inputSchema": schema(map[string]any{"text": text, "indent": map[string]any{"type": "integer", "minimum": 0, "maximum": 8, "default": 2, "description": "0 compacts; 1–8 uses that many spaces."}}), "annotations": annotations},
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// MCP serves newline-delimited standard JSON-RPC over stdio. Stdout is protocol
// only. The stateless read-only tools need no background worker or cancellation.
func MCP(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), MaxMessageBytes)
	encoder := json.NewEncoder(output)
	initialized := false
	negotiated := ""
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var request rpcRequest
		code, message := 0, ""
		if !json.Valid(raw) {
			code, message = -32700, "Parse error"
		} else if json.Unmarshal(raw, &request) != nil || request.JSONRPC != "2.0" || request.Method == "" || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			code, message = -32600, "Invalid Request"
		}
		if code == 0 && len(request.ID) == 0 {
			// Notifications, including initialized/cancelled, must not get replies.
			continue
		}
		if code == 0 && len(request.ID) > 0 {
			var idValue any
			if json.Unmarshal(request.ID, &idValue) != nil {
				code, message = -32600, "Invalid Request"
			} else {
				switch idValue.(type) {
				case string, float64:
				default:
					code, message = -32600, "Invalid Request"
					request.ID = nil
				}
			}
		}
		id := request.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		var result any
		if code == 0 {
			switch request.Method {
			case "initialize":
				var params struct {
					ProtocolVersion string `json:"protocolVersion"`
				}
				if json.Unmarshal(request.Params, &params) != nil || params.ProtocolVersion == "" {
					code, message = -32602, "protocolVersion is required"
					break
				}
				version := params.ProtocolVersion
				switch version {
				case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				default:
					version = "2025-06-18"
				}
				negotiated = version
				initialized = true
				result = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "botsteam-sample-tools", "version": "1.0.0"}}
			case "ping":
				result = map[string]any{}
			case "tools/list", "tools/call":
				if !initialized {
					code, message = -32600, "Initialize first"
					break
				}
				if request.Method == "tools/list" {
					result = map[string]any{"tools": toolCatalog()}
					break
				}
				var params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				}
				if json.Unmarshal(request.Params, &params) != nil || (params.Name != "text_stats" && params.Name != "json_format") {
					code, message = -32602, "Unknown tool or invalid parameters"
					break
				}
				value, err := Execute(params.Name, params.Arguments)
				if err != nil {
					result = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
				} else {
					text, _ := json.Marshal(value)
					result = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}}
					// Old clients still receive the same result as ordinary text content.
					if negotiated >= "2025-06-18" {
						result.(map[string]any)["structuredContent"] = value
					}
				}
			default:
				code, message = -32601, "Method not found"
			}
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": id}
		if code != 0 {
			reply["error"] = map[string]any{"code": code, "message": message}
		} else {
			reply["result"] = result
		}
		if err := encoder.Encode(reply); err != nil {
			return err
		}
	}
	return scanner.Err()
}

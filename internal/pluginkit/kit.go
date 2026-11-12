// Package pluginkit is the shared runtime of BotsTeam's official native
// plugins: exactly one protocol-v1 request per process, strict arguments,
// bounded output and workspace-confined read-only file access. Programs built
// on it are still trusted host programs, not sandboxed code.
package pluginkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	ProtocolVersion = 1
	MaxRequestBytes = 256 << 10
	// The host retains at most 1 MiB of stdout; leave room for the envelope.
	MaxResultBytes = 768 << 10
)

// Context is supplied by the host, never by the model.
type Context struct {
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	Workspace string `json:"workspace"`
}

// Handler returns a JSON-serializable result. Its error text is shown to the
// model and must not echo secrets or large inputs.
type Handler func(ctx Context, args json.RawMessage) (any, error)
type Tools map[string]Handler

type response struct {
	Protocol int             `json:"protocol"`
	CallID   string          `json:"call_id"`
	Result   json.RawMessage `json:"result"`
	Error    string          `json:"error,omitempty"`
}

// Main serves one request on stdin/stdout. Stdout carries the protocol only.
func Main(tools Tools) {
	if err := Serve(os.Stdin, os.Stdout, tools); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Serve handles one request. A returned error means no valid reply was written.
// Unknown envelope fields are ignored so that a newer host stays compatible.
func Serve(in io.Reader, out io.Writer, tools Tools) error {
	raw, err := io.ReadAll(io.LimitReader(in, MaxRequestBytes+1))
	if err != nil || len(raw) > MaxRequestBytes {
		return errors.New("request exceeds 256 KiB")
	}
	var req struct {
		Protocol int             `json:"protocol"`
		CallID   string          `json:"call_id"`
		Tool     string          `json:"tool"`
		Args     json.RawMessage `json:"args"`
		Context  Context         `json:"context"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Protocol != ProtocolVersion || req.CallID == "" {
		return errors.New("invalid protocol-v1 request")
	}
	reply := response{Protocol: ProtocolVersion, CallID: req.CallID, Result: json.RawMessage("null")}
	result, callErr := invoke(tools, req.Tool, req.Context, req.Args)
	if callErr == nil {
		body, marshalErr := Marshal(result)
		switch {
		case marshalErr != nil:
			callErr = errors.New("result is not JSON-serializable")
		case len(body) > MaxResultBytes:
			callErr = errors.New("result exceeds 768 KiB; narrow the request")
		default:
			reply.Result = body
		}
	}
	if callErr != nil {
		reply.Error = clip(callErr.Error(), 900)
		if reply.Error == "" {
			reply.Error = "plugin error"
		}
	}
	body, err := Marshal(reply)
	if err != nil {
		return err
	}
	_, err = out.Write(append(body, '\n'))
	return err
}

func invoke(tools Tools, name string, ctx Context, args json.RawMessage) (result any, err error) {
	handler, ok := tools[name]
	if !ok {
		return nil, errors.New("unknown tool")
	}
	defer func() {
		if recover() != nil {
			result, err = nil, errors.New("internal plugin error")
		}
	}()
	return handler(ctx, args)
}

// Marshal encodes without HTML escaping, so text stays compact and readable.
func Marshal(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// DecodeArgs strictly decodes one JSON object; unknown arguments are rejected.
// Errors name the offending argument but never echo a supplied value.
func DecodeArgs(raw json.RawMessage, value any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || len(raw) > 128<<10 {
		return errors.New("arguments must be one JSON object matching the tool's input schema")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return fmt.Errorf("argument %q has the wrong type", typeErr.Field)
		}
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return fmt.Errorf("unknown argument %s", field)
		}
		return errors.New("arguments must be one JSON object matching the tool's input schema")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("arguments must be one JSON object")
	}
	return nil
}

func clip(text string, limit int) string {
	runes := []rune(strings.ReplaceAll(text, "\x00", ""))
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return string(runes)
}

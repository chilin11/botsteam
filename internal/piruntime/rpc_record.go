package piruntime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Keep the existing 8 MiB limit for all ordinary wire records and forwarded
// events. Native Pi's final agent_end additionally repeats the entire low-level
// run, including tool results already delivered independently. Only that known
// wire shape gets a bounded larger read so its redundant history can be removed.
const maxAgentEndBytes = 32 << 20

var errRecordTooLarge = errors.New("Pi stdout record exceeds 8 MiB limit")
var errInvalidRecord = errors.New("invalid Pi JSONL record")

// Canonical native Pi puts its discriminant first. This is only an allocation
// hint: no meaning or successful result is inferred until the complete record
// has passed UTF-8, JSON and shape validation.
func nativeAgentEndPrefix(first []byte) bool {
	d := json.NewDecoder(bytes.NewReader(first))
	open, e1 := d.Token()
	key, e2 := d.Token()
	kind, e3 := d.Token()
	return e1 == nil && e2 == nil && e3 == nil && open == json.Delim('{') && key == "type" && kind == "agent_end"
}

func readRPCRecord(r *bufio.Reader) ([]byte, bool, error) {
	first, err := r.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		if errors.Is(err, io.EOF) && len(first) > 0 {
			err = nil // JSONL also permits its last record to end at EOF.
		}
		return bytes.TrimSuffix(first, []byte("\n")), false, err
	}
	// Preserve Scanner's old framing boundary: the line delimiter also
	// uses one byte of its maximum buffer, including for ordinary lines.
	limit := maxRecordBytes - 1
	if nativeAgentEndPrefix(first) {
		limit = maxAgentEndBytes - 1
	}
	raw := append(make([]byte, 0, len(first)*2), first...)
	for {
		part, err := r.ReadSlice('\n')
		part = bytes.TrimSuffix(part, []byte("\n"))
		if len(part) > limit-len(raw) {
			return nil, false, errRecordTooLarge
		}
		if len(raw)+len(part) > cap(raw) {
			// append's usual growth may allocate past the explicit limit.
			n := min(limit, max(len(raw)+len(part), 2*cap(raw)))
			buf := make([]byte, len(raw), n)
			copy(buf, raw)
			raw = buf
		}
		raw = append(raw, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		if len(raw) < maxRecordBytes {
			return raw, false, nil
		}
		record, err := compactAgentEnd(raw)
		return record, err == nil, err
	}
}

// These span helpers are used only on a complete record already checked with
// json.Valid. They avoid copying potentially multi-megabyte skipped JSON values.
func jsonSpace(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
		i++
	}
	return i
}

func jsonStringEnd(raw []byte, i int) int {
	for i++; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(raw)
}

func jsonValueEnd(raw []byte, i int) int {
	switch raw[i] {
	case '"':
		return jsonStringEnd(raw, i)
	case '{', '[':
		depth := 0
		for i < len(raw) {
			switch raw[i] {
			case '"':
				i = jsonStringEnd(raw, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return i
	default:
		for i < len(raw) {
			switch raw[i] {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				return i
			}
			i++
		}
		return i
	}
}

func jsonObjectFields(raw []byte, visit func(key string, value []byte) bool) bool {
	i := jsonSpace(raw, 0)
	if i == len(raw) || raw[i] != '{' {
		return false
	}
	i = jsonSpace(raw, i+1)
	for fields := 0; raw[i] != '}'; fields++ {
		end := jsonStringEnd(raw, i)
		var key string
		if fields >= 128 || end-i > 128 || json.Unmarshal(raw[i:end], &key) != nil {
			return false
		}
		i = jsonSpace(raw, jsonSpace(raw, end)+1) // skip colon
		end = jsonValueEnd(raw, i)
		if !visit(key, raw[i:end]) {
			return false
		}
		i = jsonSpace(raw, end)
		if raw[i] == ',' {
			i = jsonSpace(raw, i+1)
		}
	}
	return true
}

// agentEndLastAssistant returns errInvalidRecord for a malformed shape and
// errRecordTooLarge for a well-formed history it cannot safely shorten.
func agentEndLastAssistant(raw []byte) (json.RawMessage, error) {
	i := jsonSpace(raw, 0)
	if i == len(raw) || raw[i] != '[' {
		return nil, errInvalidRecord
	}
	var last json.RawMessage
	i = jsonSpace(raw, i+1)
	for messages := 0; raw[i] != ']'; messages++ {
		start, end := i, jsonValueEnd(raw, i)
		var role string
		roleSeen := false
		if messages >= 4096 || !jsonObjectFields(raw[start:end], func(k string, v []byte) bool {
			if k != "role" {
				return true
			}
			if roleSeen || len(v) > 32 || json.Unmarshal(v, &role) != nil {
				return false
			}
			roleSeen = true
			return true
		}) {
			return nil, errInvalidRecord
		}
		switch role {
		case "user":
			last = nil // no fallback to a reply from an earlier turn
		case "assistant":
			last = raw[start:end]
		case "toolResult":
			// Tool receipts and output are separate, earlier RPC events; those
			// records must remain intact and are never compacted here.
		default:
			// A valid but unrecognized message (e.g. a custom extension role)
			// may be meaningful. Never drop it: report the original size limit.
			return nil, errRecordTooLarge
		}
		i = jsonSpace(raw, end)
		if raw[i] == ',' {
			i = jsonSpace(raw, i+1)
		}
	}
	return last, nil
}

func compactAgentEnd(raw []byte) ([]byte, error) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, errInvalidRecord
	}
	var end struct {
		Type     string            `json:"type"`
		Messages []json.RawMessage `json:"messages"`
		Error    json.RawMessage   `json:"error,omitempty"`
		Retry    *bool             `json:"willRetry,omitempty"`
	}
	seen := make(map[string]bool, 4)
	var messagesErr error
	unknown := false
	valid := jsonObjectFields(raw, func(k string, v []byte) bool {
		if seen[k] {
			return false
		}
		seen[k] = true
		switch k {
		case "type":
			return len(v) <= 32 && json.Unmarshal(v, &end.Type) == nil && end.Type == "agent_end"
		case "messages":
			last, err := agentEndLastAssistant(v)
			if last != nil {
				end.Messages = []json.RawMessage{last}
			}
			messagesErr = err
			return !errors.Is(err, errInvalidRecord)
		case "error":
			if len(v) > 32<<10 {
				return false
			}
			end.Error = v
			return true
		case "willRetry":
			return len(v) <= 5 && json.Unmarshal(v, &end.Retry) == nil && end.Retry != nil
		default:
			unknown = true // an unknown field may be meaningful, never drop it
			return true
		}
	})
	if !valid || !seen["type"] || !seen["messages"] {
		return nil, errInvalidRecord
	}
	// Well-formed, but not a shape this projection can shorten without loss:
	// keep the ordinary oversized-record diagnosis instead of "invalid".
	if unknown || messagesErr != nil {
		return nil, errRecordTooLarge
	}
	if len(end.Messages) == 0 && (len(end.Error) == 0 || bytes.Equal(end.Error, []byte("null"))) {
		return nil, errRecordTooLarge
	}
	if len(end.Messages) != 0 && len(end.Messages[0]) > maxRecordBytes-128-len(end.Error) {
		return nil, errRecordTooLarge // the current assistant message itself is not redundant
	}
	small, err := json.Marshal(end)
	if err != nil {
		return nil, errInvalidRecord
	}
	if len(small) >= maxRecordBytes {
		return nil, errRecordTooLarge
	}
	return small, nil
}

func wireSettled(raw []byte) (aborted, valid bool) {
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return false, false
	}
	var kind string
	seenType, seenAbort := false, false
	valid = jsonObjectFields(raw, func(k string, v []byte) bool {
		switch k {
		case "type":
			if seenType {
				return false
			}
			seenType = true
			return len(v) <= 32 && json.Unmarshal(v, &kind) == nil && kind == "agent_settled"
		case "aborted":
			if seenAbort {
				return false
			}
			seenAbort = true
			switch string(v) {
			case "true":
				aborted = true
				return true
			case "false":
				return true
			default:
				return false
			}
		default:
			return false
		}
	})
	return aborted, valid && seenType
}

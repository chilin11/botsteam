package acp

import (
	"bytes"
	"context"
	"encoding/binary"
	"regexp"
	"strconv"
	"time"
)

// AGY 1.5.18 records native run_command results locally even when ACP omits
// tool_call_update. This is a narrow, read-only compatibility check for that
// version, not a general parser or a way to grant/re-run a command.
const commandReceiptVersion = "1.5.18"

// wireBytes extracts one protobuf bytes field along a known path. Unknown or
// malformed wire data yields no receipt. Do not decode general AGY payloads.
func wireBytes(data []byte, want ...uint64) []byte {
	for _, field := range want {
		var value []byte
		for len(data) > 0 {
			tag, n := binary.Uvarint(data)
			if n <= 0 || tag>>3 == 0 {
				return nil
			}
			data = data[n:]
			switch tag & 7 {
			case 0:
				_, n = binary.Uvarint(data)
			case 1:
				n = 8
			case 2:
				size, head := binary.Uvarint(data)
				if head <= 0 || size > uint64(len(data)-head) {
					return nil
				}
				n = head + int(size)
				if tag>>3 == field {
					if value != nil {
						return nil
					}
					value = data[head:n]
				}
			case 5:
				n = 4
			default:
				return nil
			}
			if n <= 0 || n > len(data) {
				return nil
			}
			data = data[n:]
		}
		data = value
	}
	return data
}

var commandExitLine = regexp.MustCompile(`^Command exited with code (-?[0-9]{1,10})\.$`)

// Parse only AGY's status header, never a look-alike in the command output.
func commandExit(payload []byte) (int, bool) {
	header := wireBytes(payload, 140, 2, 1)
	if len(header) > 1024 {
		header = header[:1024]
	}
	lines := bytes.SplitN(header, []byte("\n"), 12)
	for i, line := range lines {
		if len(line) == 0 || i == 0 && bytes.HasPrefix(line, []byte("The tool's output was truncated due to being too long. You can find the full output in a file at ")) || bytes.Equal(line, []byte("Here is a preview with the middle of the output truncated:")) {
			continue
		}
		if stamp, ok := bytes.CutPrefix(line, []byte("Created At: ")); ok {
			if _, err := time.Parse(time.RFC3339Nano, string(stamp)); err != nil {
				return 0, false
			}
			continue
		}
		if bytes.HasPrefix(line, []byte("Command output:")) || bytes.HasPrefix(line, []byte("```")) {
			break
		}
		if stamp, ok := bytes.CutPrefix(line, []byte("Completed At: ")); ok && i+1 < len(lines) {
			if _, err := time.Parse(time.RFC3339Nano, string(stamp)); err != nil {
				return 0, false
			}
			match := commandExitLine.FindSubmatch(lines[i+1])
			if match == nil {
				return 0, false
			}
			code, err := strconv.ParseInt(string(match[1]), 10, 32)
			return int(code), err == nil
		}
		// Only the host's optional truncation preamble may appear first.
		break
	}
	return 0, false
}

func (b *bridge) reconcileCommands(ctx context.Context, after int64) {
	b.mu.Lock()
	pending := make(map[string]bool)
	for id, st := range b.tools {
		if st.nativeCommand() && !st.ended {
			pending[id] = true
		}
	}
	b.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	db, ok := openSteps(b.m.sessionDB(b.sessionID))
	if !ok {
		return
	}
	defer db.Close()
	// Bounded to completed AGY tool records from this turn, and to actual
	// run_command steps. IDs from nested arguments/output never qualify.
	rows, err := db.QueryContext(ctx, `SELECT metadata,step_payload FROM steps
		WHERE idx>? AND step_type=132 AND status=3 AND step_format=0
		AND length(metadata)<=65536 AND length(step_payload)<=1048576
		AND instr(metadata,'run_command')>0 ORDER BY idx DESC LIMIT 128`, after)
	if err != nil {
		return
	}
	defer rows.Close()
	type result struct {
		id   string
		code int
	}
	var results []result
	for rows.Next() {
		var meta, payload []byte
		if rows.Scan(&meta, &payload) != nil {
			return
		}
		id := string(wireBytes(meta, 4, 1))
		if !pending[id] || !bytes.Equal(wireBytes(meta, 4, 2), []byte("run_command")) || !bytes.Equal(wireBytes(payload, 5, 4, 1), []byte(id)) {
			continue
		}
		if code, ok := commandExit(payload); ok {
			results = append(results, result{id, code})
			delete(pending, id)
		}
	}
	_ = rows.Close() // don't hold a SQLite read transaction while emitting events
	for i := len(results) - 1; i >= 0; i-- {
		r := results[i]
		// Keep the output text agy reported for this call, if it already did.
		failed, text := r.code != 0, ""
		b.mu.Lock()
		if st := b.tools[r.id]; st != nil && st.reported != nil {
			failed, text = failed || st.reported.failed, st.reported.text
		}
		b.mu.Unlock()
		b.settleTool(r.id, failed, text, &r.code, false)
	}
}

package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

const outputScope = ` FROM events e CROSS JOIN tasks t CROSS JOIN runs r CROSS JOIN (SELECT julianday(?) AS today)
 WHERE e.type='tool_execution_end' AND octet_length(e.payload)>4096
 AND t.id=e.task_id AND t.status='completed'
 AND r.id=e.run_id AND r.task_id=t.id AND r.status='settled' AND r.exit_code=0 AND r.error_message=''
 AND max(julianday(t.updated_at),julianday(e.created_at),julianday(r.finished_at)) < today-CASE WHEN t.parent_id='' THEN 30 ELSE 7 END
 AND (t.parent_id='' OR EXISTS(SELECT 1 FROM tasks p WHERE p.id=t.parent_id AND p.status='completed'))
 AND NOT EXISTS(SELECT 1 FROM runs a WHERE a.task_id=t.id AND (a.finished_at IS NULL OR a.status IN ('running','starting')))
 AND NOT EXISTS(SELECT 1 FROM task_plan_drafts d WHERE d.root_task_id=t.id AND d.state IN ('drafting','awaiting_confirmation'))
 AND NOT EXISTS(SELECT 1 FROM command_jobs j WHERE j.task_id=t.id AND j.state IN ('foreground','background','unknown'))`

type outputChange struct {
	id            int64
	before, after string
}

// Release the single SQLite connection between pages and during JSON processing.
func (s *Store) scanOutputs(ctx context.Context, now time.Time, start int64, automatic bool, visit func(outputChange) bool) (int64, error) {
	var end int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(id),0) FROM events`).Scan(&end); err != nil {
		return 0, err
	}
	for page := 0; start < end; page++ {
		if automatic && page == 16 {
			return start, nil
		}
		var high int64
		if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(id),?) FROM (SELECT id FROM events WHERE id>? AND id<=? ORDER BY id LIMIT 512)`, end, start, end).Scan(&high); err != nil {
			return 0, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.payload `+outputScope+` AND e.id>? AND e.id<=? ORDER BY e.id LIMIT 32`, now, start, high)
		if err != nil {
			return 0, err
		}
		var batch []outputChange
		bytes := 0
		for rows.Next() {
			var row outputChange
			if err = rows.Scan(&row.id, &row.before); err != nil {
				rows.Close()
				return 0, err
			}
			batch = append(batch, row)
			bytes += len(row.before)
			if bytes >= 1<<20 {
				break
			}
		}
		if err = rows.Close(); err != nil {
			return 0, err
		}
		if err = rows.Err(); err != nil {
			return 0, err
		}
		for _, row := range batch {
			if row.after = trimOutput(row.before); row.after != "" && !visit(row) {
				return row.id, nil
			}
		}
		if len(batch) == 32 || bytes >= 1<<20 {
			start = batch[len(batch)-1].id
		} else {
			start = high
		}
	}
	return 0, nil
}

// Only the public tool projection and legacy single text blocks are understood.
// Never shorten arguments, structured receipts, diagnostics or write evidence.
func trimOutput(raw string) string {
	if !utf8.ValidString(raw) || !json.Valid([]byte(raw)) {
		return ""
	}
	var event map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&event) != nil || event["type"] != "tool_execution_end" || event["isError"] != false || event["outputPruned"] != nil {
		return ""
	}
	switch event["toolName"] {
	case "bash", "powershell", "read", "grep", "find", "ls":
	default:
		return ""
	}
	for _, key := range []string{"outcomeUnconfirmed", "background"} {
		if v := event[key]; v != nil && v != false {
			return ""
		}
	}
	result, _ := event["result"].(map[string]any)
	if event["error"] != nil || result["error"] != nil {
		return ""
	}
	if v := result["isError"]; v != nil && v != false {
		return ""
	}
	details, _ := result["details"].(map[string]any)
	structured, _ := result["structuredContent"].(map[string]any)
	for _, code := range []any{event["exitCode"], details["exitCode"], structured["exit_code"]} {
		if code != nil && code != json.Number("0") {
			return ""
		}
	}
	target, key := event, "summary"
	if result != nil {
		blocks, _ := result["content"].([]any)
		if len(blocks) != 1 {
			return ""
		}
		target, _ = blocks[0].(map[string]any)
		if target["type"] != "text" {
			return ""
		}
		key = "text"
	} else if _, ok := event["result"].(string); ok {
		key = "result"
	}
	text, _ := target[key].(string)
	if len(text) <= 4096 || strings.Contains(text, "/pull/") {
		return ""
	}
	// Current summaries were redacted by toolEventPayload. Redact legacy output
	// before cutting, while credential prefixes are still present.
	if key != "summary" {
		text = permissions.RedactAuditText(text)
	}
	start := max(0, len(text)-2048)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	target[key] = text[start:]
	event["outputPruned"] = true
	event["outputTruncated"] = true
	out, err := json.Marshal(event)
	if err != nil || len(out) >= len(raw) {
		return ""
	}
	return string(out)
}

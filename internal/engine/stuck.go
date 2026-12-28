package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

var errStuckDetected = errors.New("stuck_detected")

const stuckWindow = 12
const stuckPending = 64

type stuckPattern struct {
	rule, tool   string
	args, result [32]byte
}

type stuckNotice struct {
	Rule  string `json:"rule"`
	Count int    `json:"count"`
	Phase string `json:"phase"`
	Tool  string `json:"tool"`
}

func (n stuckNotice) payload() string { b, _ := json.Marshal(n); return string(b) }

type stuckEdit struct {
	path, before, after string
	existed             bool
}

type stuckCall struct {
	tool, path string
	args       [32]byte
	ignore     bool
}

// The event pump orders completions. Publication receipts can arrive before the
// pump reaches their start record, and are never inferred from the model input.
type StuckDetector struct {
	mu        sync.Mutex
	pending   map[string]stuckCall
	edits     map[string]stuckEdit
	seen      map[string]bool
	history   []stuckPattern
	writes    []stuckEdit
	pattern   stuckPattern
	wire      string
	delivered bool
	after     int
	nudges    chan string
	detected  chan struct{}
	terminal  stuckNotice
}

func newStuckDetector() *StuckDetector {
	return &StuckDetector{
		pending: make(map[string]stuckCall), edits: make(map[string]stuckEdit),
		seen: make(map[string]bool), nudges: make(chan string, 1), detected: make(chan struct{}),
	}
}

// ObservePublishedEdit accepts only exact, non-private executor receipts. exists
// describes the pre-image; the post-image of write/edit always exists.
func (e *Engine) ObservePublishedEdit(taskID, runID, callID, path, beforeHash, afterHash string, exists bool) {
	e.mu.Lock()
	j := e.jobs[taskID]
	if j == nil || j.runID != runID || runID == "" || j.ctx.Err() != nil || e.activeRuns[taskID] == nil || j.stuck == nil {
		e.mu.Unlock()
		return
	}
	d := j.stuck
	e.mu.Unlock()
	path = filepath.ToSlash(filepath.Clean(path))
	if len(path) > 4096 || len(beforeHash) > 128 || len(afterHash) > 128 || !filepath.IsLocal(path) || path == "." || permissions.ClassifyPath(path) != permissions.PathNormal || callID == "" || len(callID) > 256 || afterHash == "" || (exists && beforeHash == "") {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.edits[callID]; ok {
		d.edits[callID] = stuckEdit{}
		return
	}
	if len(d.edits) < stuckPending {
		d.edits[callID] = stuckEdit{path, beforeHash, afterHash, exists}
	}
}

func (d *StuckDetector) reset() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.clearProgress()
	for id, c := range d.pending {
		c.ignore = true
		d.pending[id] = c
	}
}

func (d *StuckDetector) clearProgress() {
	d.history = nil
	d.writes = nil
	d.wire = ""
	d.after = 0
	d.delivered = false
	d.pattern = stuckPattern{}
}

func (d *StuckDetector) enqueue() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.wire != "" {
		select {
		case d.nudges <- d.wire:
		default:
		}
	}
}

func (d *StuckDetector) current(wire string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return wire != "" && wire == d.wire && !d.delivered && d.terminal.Rule == ""
}

func (d *StuckDetector) confirm(wire string) *stuckNotice {
	d.mu.Lock()
	defer d.mu.Unlock()
	if wire == "" || wire != d.wire || d.delivered {
		return nil
	}
	d.delivered = true
	for id, c := range d.pending {
		c.ignore = true
		d.pending[id] = c
	}
	return &stuckNotice{d.pattern.rule, 0, "delivered", d.pattern.tool}
}

func stuckHash(v any) [32]byte { b, _ := json.Marshal(v); return sha256.Sum256(b) }

func stuckReadOnly(tool string) bool {
	switch tool {
	case "read", "ls", "find", "grep", "code_query", "memory_search", "memory_list", "skill_read", "skill_list", "team_list", "task_result", "task_history", "web_search", "web_fetch":
		return true
	}
	return false
}

func stuckExempt(tool string, args map[string]any) bool {
	switch tool {
	case "ask_user", "task_wait", "task_stop", "command_job", "command_status", "command_wait", "approval", "request_approval":
		return true
	case "preview_service":
		return args["action"] == "status"
	}
	return args["job_id"] != nil || args["background"] == true
}

func stuckIncomplete(m map[string]any) bool {
	for _, k := range []string{"truncated", "outputTruncated", "outcomeUnconfirmed", "background", "isPartial"} {
		if m[k] == true {
			return true
		}
	}
	if m["state"] == "running" && m["job_id"] != nil {
		return true
	}
	for _, k := range []string{"details", "structuredContent", "truncation"} {
		if sub, ok := m[k].(map[string]any); ok && stuckIncomplete(sub) {
			return true
		}
	}
	return false
}

// The command bridge embeds a fresh job ID and revision in every text result.
// Strip them only for matching foreground receipts, never arbitrary JSON output.
func stuckErrorHash(tool string, result map[string]any) [32]byte {
	content, _ := result["content"].([]any)
	if tool == "bash" && len(content) == 1 {
		meta, _ := result["structuredContent"].(map[string]any)
		block, _ := content[0].(map[string]any)
		text, _ := block["text"].(string)
		var receipt CommandJobResult
		if json.Unmarshal([]byte(text), &receipt) == nil && receipt.JobID != "" && receipt.JobID == meta["job_id"] && receipt.State == meta["state"] {
			receipt.JobID, receipt.Revision = "", 0
			return stuckHash(receipt)
		}
	}
	return stuckHash(content)
}

func (d *StuckDetector) toolEvent(kind string, raw []byte, payload string) *stuckNotice {
	var ev struct {
		ToolName, ToolCallID                                                  string
		Args, Result                                                          map[string]any
		Truncated, OutcomeUnconfirmed, Background, IsPartial, OutputTruncated bool
	}
	var projected struct {
		Type, ToolName, ToolCallID                                                 string
		IsError, OutcomeUnconfirmed, Background, OutputTruncated, CommandTruncated bool
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&ev) != nil || json.Unmarshal([]byte(payload), &projected) != nil || projected.Type != kind ||
		projected.ToolName != ev.ToolName || projected.ToolCallID != ev.ToolCallID ||
		strings.TrimSpace(ev.ToolCallID) == "" || len(ev.ToolCallID) > 256 || ev.ToolName == "" || len(ev.ToolName) > 128 {
		d.reset()
		return nil
	}
	id, tool := ev.ToolCallID, ev.ToolName
	invalid := ev.Truncated || ev.IsPartial || ev.OutputTruncated || ev.OutcomeUnconfirmed || ev.Background ||
		projected.OutcomeUnconfirmed || projected.Background || projected.OutputTruncated || projected.CommandTruncated
	var args, result [32]byte
	if ev.Args != nil {
		args = stuckHash(ev.Args)
	}
	if projected.IsError {
		// Elapsed time and other volatile execution metadata are not error identity.
		result = stuckErrorHash(tool, ev.Result)
	} else if ev.Result != nil {
		result = stuckHash(ev.Result)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.terminal.Rule != "" {
		return nil
	}
	if kind == "tool_execution_start" {
		// Overlaps are not a sequence of model decisions. Discard the entire group.
		overlap := len(d.pending) > 0
		if overlap {
			for key, c := range d.pending {
				c.ignore = true
				d.pending[key] = c
			}
		}
		if len(d.pending) >= stuckPending || len(d.seen) >= 8192 {
			d.clearProgress()
			return nil
		}
		path, _ := ev.Args["path"].(string)
		ignore := overlap || invalid || len(path) > 4096 || d.seen[id] || ev.Args == nil || stuckExempt(tool, ev.Args)
		if ignore {
			path = ""
			d.clearProgress()
		}
		d.seen[id] = true
		d.pending[id] = stuckCall{tool, filepath.ToSlash(filepath.Clean(path)), args, ignore}
		return nil
	}
	c, ok := d.pending[id]
	delete(d.pending, id)
	edit := d.edits[id]
	delete(d.edits, id)
	if ok && c.ignore {
		return nil
	}
	content, hasContent := ev.Result["content"].([]any)
	if !ok || c.tool != tool || invalid || !hasContent || stuckIncomplete(ev.Result) || (ev.Args != nil && args != c.args) {
		d.clearProgress()
		return nil
	}
	switch {
	case projected.IsError && len(content) > 0 && edit.path == "":
		return d.record(stuckPattern{"repeated_error", tool, c.args, result}, 3)
	case !projected.IsError && stuckReadOnly(tool) && len(content) > 0:
		return d.record(stuckPattern{"repeated_read", tool, c.args, result}, 4)
	case !projected.IsError && (tool == "edit" || tool == "write") && edit.path != "" && c.path == edit.path:
		return d.recordEdit(tool, edit)
	default:
		d.clearProgress()
		return nil
	}
}

func (d *StuckDetector) recordEdit(tool string, edit stuckEdit) *stuckNotice {
	if edit.existed && edit.before == edit.after {
		return d.record(stuckPattern{}, 0)
	}
	var previous stuckEdit
	for i := len(d.writes) - 1; i >= 0; i-- {
		if d.writes[i].path == edit.path {
			previous = d.writes[i]
			break
		}
	}
	// Keep the three preceding effective writes for the next four-write window.
	d.writes = append(d.writes, edit)
	if len(d.writes) > 3 {
		d.writes = d.writes[1:]
	}
	if !previous.existed || !edit.existed || previous.after != edit.before || previous.before != edit.after {
		return d.record(stuckPattern{}, 0)
	}
	a, b := edit.before, edit.after
	if a > b {
		a, b = b, a
	}
	return d.record(stuckPattern{"write_ping_pong", tool, stuckHash(edit.path), stuckHash([]string{a, b})}, 2)
}

func (d *StuckDetector) record(p stuckPattern, threshold int) *stuckNotice {
	tool := p.tool
	if len(d.history) == stuckWindow {
		d.history = d.history[1:]
	}
	d.history = append(d.history, p)
	if p.rule == "write_ping_pong" && d.pattern.rule == p.rule {
		p.tool = d.pattern.tool
	}
	if d.wire != "" && d.pattern == p {
		if d.delivered {
			d.after++
			if d.after == 2 {
				d.terminal = stuckNotice{p.rule, d.after, "detected", tool}
				close(d.detected)
			}
		}
		return nil
	}
	d.wire = ""
	d.after = 0
	d.delivered = false
	d.pattern = stuckPattern{}
	if threshold == 0 {
		return nil
	}
	if p.rule != "write_ping_pong" {
		if len(d.history) < threshold {
			return nil
		}
		for _, h := range d.history[len(d.history)-threshold:] {
			if h != p {
				return nil
			}
		}
	}
	d.pattern = p
	d.wire = "[BotsTeam internal " + core.NewID("nudge") + "]\nRepeated tool calls are making no progress. Change approach now, or stop and explain the blocker and remaining work."
	return &stuckNotice{p.rule, threshold, "nudge", tool}
}

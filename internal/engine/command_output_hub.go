package engine

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	commandHubMaxBytesPerTool = 256 * 1024 // 256 KiB bounded memory ring per command
	commandHubMaxStreams      = 128
	commandHubRetention       = 10 * time.Minute
)

// CommandOutputSnapshot is a point-in-time view of one command's live output buffer.
type CommandOutputSnapshot struct {
	TaskID     string `json:"task_id"`
	ToolCallID string `json:"tool_call_id"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated"`
	Done       bool   `json:"done"`
	TotalBytes int    `json:"total_bytes"`
}

// CommandOutputUpdate is one live change to a command's buffer: either an
// appended Delta, or (Reset) a replacement of the whole buffered Output.
type CommandOutputUpdate struct {
	Delta  string
	Reset  bool
	Output string
}

type commandOutputStream struct {
	taskID     string
	toolCallID string
	buf        []byte
	truncated  bool
	done       bool
	supervised bool
	totalBytes int
	updatedAt  time.Time
	subs       map[chan CommandOutputUpdate]struct{}
}

// CommandOutputHub keeps high-frequency live stdout/stderr deltas in bounded
// server memory instead of writing them into SQLite. Clients subscribe only
// when expanding a running command card.
type CommandOutputHub struct {
	mu      sync.Mutex
	streams map[string]*commandOutputStream
	maxBuf  int

	jobsOnce sync.Once
	jobs     *CommandJobs
}

func newCommandOutputHub() *CommandOutputHub {
	return &CommandOutputHub{
		streams: map[string]*commandOutputStream{},
		maxBuf:  commandHubMaxBytesPerTool,
	}
}

func commandHubKey(taskID, toolCallID string) string {
	return taskID + "\x00" + toolCallID
}

func (h *CommandOutputHub) streamLocked(taskID, toolCallID string) *commandOutputStream {
	key := commandHubKey(taskID, toolCallID)
	s := h.streams[key]
	if s == nil {
		h.evictLocked(time.Now())
		s = &commandOutputStream{
			taskID:     taskID,
			toolCallID: toolCallID,
			subs:       map[chan CommandOutputUpdate]struct{}{},
		}
		h.streams[key] = s
	}
	return s
}

// appendLocked appends chunk to the bounded ring, trimming on newline
// boundaries so ANSI escape codes and UTF-8 runes are never split.
func (h *CommandOutputHub) appendLocked(s *commandOutputStream, chunk string) {
	s.buf = append(s.buf, chunk...)
	if len(s.buf) > h.maxBuf {
		excess := len(s.buf) - h.maxBuf
		// Advance to the next newline so ANSI sequences / lines stay intact.
		if nl := bytes.IndexByte(s.buf[excess:], '\n'); nl >= 0 && excess+nl+1 < len(s.buf) {
			excess += nl + 1
		} else {
			for excess < len(s.buf) && !utf8.RuneStart(s.buf[excess]) {
				excess++
			}
		}
		s.buf = append([]byte(nil), s.buf[excess:]...)
		s.truncated = true
	}
}

func (h *CommandOutputHub) broadcastLocked(s *commandOutputStream, upd CommandOutputUpdate) {
	for ch := range s.subs {
		select {
		case ch <- upd:
		default: // slow subscriber drops this update; snapshot always remains bounded
		}
	}
}

// Publish appends a stdout/stderr delta into the bounded memory ring.
func (h *CommandOutputHub) Publish(taskID, toolCallID, chunk string) {
	if h == nil || taskID == "" || toolCallID == "" || chunk == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streamLocked(taskID, toolCallID)
	if s.done || s.supervised {
		return
	}
	s.updatedAt = time.Now()
	s.totalBytes += len(chunk)
	h.appendLocked(s, chunk)
	h.broadcastLocked(s, CommandOutputUpdate{Delta: chunk})
}

// PublishSnapshot records a tool's cumulative partial output (Pi's bash sends
// the whole current output, tail-truncated, on every update). When the new
// snapshot extends the buffer only the suffix is broadcast; otherwise (the
// tool trimmed its head, or our ring did) the buffer is replaced and
// subscribers receive a Reset.
func (h *CommandOutputHub) PublishSnapshot(taskID, toolCallID, full string) {
	if h == nil || taskID == "" || toolCallID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streamLocked(taskID, toolCallID)
	if s.done || s.supervised {
		return
	}
	s.updatedAt = time.Now()
	if !s.truncated && strings.HasPrefix(full, string(s.buf)) {
		delta := full[len(s.buf):]
		if delta == "" {
			return
		}
		s.totalBytes += len(delta)
		h.appendLocked(s, delta)
		h.broadcastLocked(s, CommandOutputUpdate{Delta: delta})
		return
	}
	s.buf, s.truncated, s.totalBytes = s.buf[:0], false, len(full)
	h.appendLocked(s, full)
	h.broadcastLocked(s, CommandOutputUpdate{Reset: true, Output: string(s.buf)})
}

// Finish closes a legacy stream. Managed streams ignore Pi tool_end (and any
// task-level cleanup); their process supervisor alone can close them.
func (h *CommandOutputHub) Finish(taskID, toolCallID string) {
	if h == nil || taskID == "" || toolCallID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s == nil || s.done || s.supervised {
		return
	}
	finishCommandStream(s)
}

func finishCommandStream(s *commandOutputStream) {
	s.done = true
	s.updatedAt = time.Now()
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
}

// Snapshot returns the current buffered live output for one command call.
func (h *CommandOutputHub) Snapshot(taskID, toolCallID string) (CommandOutputSnapshot, bool) {
	if h == nil || taskID == "" || toolCallID == "" {
		return CommandOutputSnapshot{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s == nil {
		return CommandOutputSnapshot{}, false
	}
	return CommandOutputSnapshot{
		TaskID:     s.taskID,
		ToolCallID: s.toolCallID,
		Output:     string(s.buf),
		Truncated:  s.truncated,
		Done:       s.done,
		TotalBytes: s.totalBytes,
	}, true
}

// Subscribe returns the initial snapshot, a live update channel (nil if already done),
// and an unsubscribe function.
func (h *CommandOutputHub) Subscribe(taskID, toolCallID string) (CommandOutputSnapshot, <-chan CommandOutputUpdate, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := commandHubKey(taskID, toolCallID)
	s := h.streams[key]
	if s == nil {
		s = h.streamLocked(taskID, toolCallID)
		s.updatedAt = time.Now()
	}
	snap := CommandOutputSnapshot{
		TaskID:     s.taskID,
		ToolCallID: s.toolCallID,
		Output:     string(s.buf),
		Truncated:  s.truncated,
		Done:       s.done,
		TotalBytes: s.totalBytes,
	}
	if s.done {
		return snap, nil, func() {}
	}
	ch := make(chan CommandOutputUpdate, 32)
	s.subs[ch] = struct{}{}
	return snap, ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if cur := h.streams[key]; cur != nil {
			if _, ok := cur.subs[ch]; ok {
				delete(cur.subs, ch)
				close(ch)
			}
		}
	}
}

func (h *CommandOutputHub) evictLocked(now time.Time) {
	for k, s := range h.streams {
		if s.done && len(s.subs) == 0 && now.Sub(s.updatedAt) > commandHubRetention {
			delete(h.streams, k)
		}
	}
	for len(h.streams) >= commandHubMaxStreams {
		var oldestKey string
		var oldestTime time.Time
		for k, s := range h.streams {
			if len(s.subs) > 0 || (s.supervised && !s.done) {
				continue
			}
			if oldestKey == "" || s.updatedAt.Before(oldestTime) {
				oldestKey, oldestTime = k, s.updatedAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(h.streams, oldestKey)
	}
}

// CommandOutput returns the Engine's live command output hub.
func (e *Engine) CommandOutput() *CommandOutputHub {
	return e.commandHub
}

// publishToolOutputDelta extracts streaming command output from tool_execution_update
// and routes it to CommandOutputHub in memory (bypassing SQLite persistence).
func (e *Engine) publishToolOutputDelta(taskID string, raw json.RawMessage) {
	if e.commandHub == nil || len(raw) == 0 {
		return
	}
	var u struct {
		ToolCallID    string `json:"toolCallId"`
		PartialResult struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"partialResult"`
		Delta string `json:"delta"`
		Chunk string `json:"chunk"`
	}
	if json.Unmarshal(raw, &u) != nil || u.ToolCallID == "" {
		return
	}
	if u.Delta != "" {
		e.commandHub.Publish(taskID, u.ToolCallID, u.Delta)
		return
	}
	if u.Chunk != "" {
		e.commandHub.Publish(taskID, u.ToolCallID, u.Chunk)
		return
	}
	// Pi's partialResult is the tool's latest cumulative output, not a delta.
	var text strings.Builder
	for _, block := range u.PartialResult.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	if text.Len() > 0 {
		e.commandHub.PublishSnapshot(taskID, u.ToolCallID, text.String())
	}
}

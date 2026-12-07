package engine

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func (h *CommandOutputHub) beginSupervised(taskID, toolCallID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := commandHubKey(taskID, toolCallID)
	if s := h.streams[key]; s != nil && s.done {
		delete(h.streams, key)
	}
	s := h.streamLocked(taskID, toolCallID)
	if s.supervised {
		return false
	}
	s.buf, s.totalBytes, s.truncated = nil, 0, false
	s.supervised, s.updatedAt = true, time.Now()
	return true
}

func (h *CommandOutputHub) publishSupervised(taskID, toolCallID, output string, size int, omitted bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s == nil || !s.supervised || s.done {
		return
	}
	s.updatedAt, s.totalBytes = time.Now(), size
	h.appendLocked(s, output)
	s.truncated = s.truncated || omitted
	if output != "" {
		h.broadcastLocked(s, CommandOutputUpdate{Delta: output})
	}
}

func (h *CommandOutputHub) finishSupervised(taskID, toolCallID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s != nil && s.supervised && !s.done {
		finishCommandStream(s)
	}
}

func (h *CommandOutputHub) supervisedTail(taskID, callID string) store.CommandJobTail {
	snap, _ := h.Snapshot(taskID, callID)
	if len(snap.Output) > store.CommandJobTailLimit {
		cut := len(snap.Output) - store.CommandJobTailLimit
		for cut < len(snap.Output) && !utf8.RuneStart(snap.Output[cut]) {
			cut++
		}
		snap.Output, snap.Truncated = snap.Output[cut:], true
	}
	return store.CommandJobTail{Output: snap.Output, Truncated: snap.Truncated, Bytes: snap.TotalBytes}
}

// stdout and stderr share a bounded record sanitizer. Unfinished records are
// not exposed during a running checkpoint. If a record cannot be bounded safely,
// withhold the rest of the stream rather than persist a suffix of a secret.
const commandOutputRecordLimit = 16 << 10

var (
	commandEscapeSequence = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\))")
	commandSensitiveKey   = regexp.MustCompile(`(?i)\b(?:[\w.-]+[-_.])?(?:api[-_]?key|(?:access[-_]?)?token|password|secret|authorization|proxy[-_]?authorization|set[-_]?cookie|cookie|credentials?|private[-_]?key)["']?[\t ]*[:=]`)
)

type commandOutputWriter struct {
	mu              sync.Mutex
	hub             *CommandOutputHub
	taskID, callID  string
	line            []byte
	total           int
	inPrivateBlock  bool
	withhold        bool
	foldedSensitive bool
	jsonDepth       int
	jsonQuoted      bool
	jsonEscaped     bool
}

func (w *commandOutputWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	size := len(p)
	if w.total <= int(^uint(0)>>1)-size {
		w.total += size
	}
	for len(p) > 0 && !w.withhold {
		n := len(p)
		if i := bytes.IndexByte(p, '\n'); i >= 0 {
			n = i + 1
		}
		if len(w.line)+n > commandOutputRecordLimit {
			w.withhold, w.line = true, nil
			w.publish("[command output withheld: record exceeds safety limit]\n", true)
			break
		}
		w.line = append(w.line, p[:n]...)
		p = p[n:]
		if w.line[len(w.line)-1] == '\n' {
			w.flushLine()
		}
	}
	w.publish("", w.withhold)
	return size, nil
}

func (w *commandOutputWriter) publish(text string, omitted bool) {
	w.hub.publishSupervised(w.taskID, w.callID, text, w.total, omitted)
}

func (w *commandOutputWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.line) > 0 && !w.withhold {
		w.flushLine()
	}
}

func (w *commandOutputWriter) flushLine() {
	line := commandEscapeSequence.ReplaceAllString(strings.ToValidUTF8(string(w.line), ""), "")
	w.line = w.line[:0]
	line = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, line)
	upper := strings.ToUpper(line)
	if w.inPrivateBlock || (strings.Contains(upper, "-----BEGIN ") && strings.Contains(upper, "PRIVATE KEY")) {
		if !w.inPrivateBlock {
			w.publish("[redacted private key]\n", false)
		}
		w.inPrivateBlock = !(strings.Contains(upper, "-----END ") && strings.Contains(upper, "PRIVATE KEY"))
		return
	}
	if w.withholdStructuredLine(line) {
		return
	}
	if w.foldedSensitive && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
		return
	}
	w.foldedSensitive = false
	if loc := commandSensitiveKey.FindStringIndex(line); loc != nil {
		value := strings.TrimSpace(line[loc[1]:])
		// A value on another line, a quoted continuation, or an object/array
		// with an unknown extent cannot safely be projected record-by-record.
		if value == "" || strings.HasSuffix(value, "\\") || strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") ||
			(strings.HasPrefix(value, `"`) && strings.Count(value, `"`) == 1) ||
			(strings.HasPrefix(value, `'`) && strings.Count(value, `'`) == 1) {
			w.withhold = true
		}
		w.foldedSensitive = true
		w.publish("[redacted credential record]\n", w.withhold)
		return
	}
	redacted := permissions.RedactAuditText(line)
	if redacted != line {
		w.publish("[redacted command output]\n", false)
		return
	}
	w.publish(line, false)
}

// A JSON value can split a quoted or Unicode-escaped credential key/value
// across records. Do not publish partial structured documents. The bracket
// scanner keeps no document bytes and ignores delimiters in quoted strings.
func (w *commandOutputWriter) withholdStructuredLine(line string) bool {
	pending := w.jsonDepth > 0
	if !pending {
		line = strings.TrimSpace(line)
		if line == "" || (line[0] != '{' && line[0] != '[') {
			return false
		}
		w.jsonEscaped, w.jsonQuoted = false, false
	}
	for _, r := range line {
		if w.jsonQuoted {
			switch {
			case w.jsonEscaped:
				w.jsonEscaped = false
			case r == '\\':
				w.jsonEscaped = true
			case r == '"':
				w.jsonQuoted = false
			}
			continue
		}
		switch r {
		case '"':
			w.jsonQuoted = true
		case '{', '[':
			w.jsonDepth++
		case '}', ']':
			w.jsonDepth--
			if w.jsonDepth == 0 {
				return pending
			}
		}
	}
	if !pending {
		w.publish("[redacted multiline structured output]\n", false)
	}
	return true
}

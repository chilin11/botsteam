package runlog

import (
	"botsteam/internal/permissions"
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// NewCapture forwards safe records and byte counters to the live view. It
// never performs disk I/O in the output drain. Finish after both pipes drain.
func NewCapture(emit func(string, int, bool)) *Capture { return &Capture{emit: emit} }

// stdout and stderr share a bounded record sanitizer. Unfinished records are
// not exposed during a running checkpoint. If a record cannot be bounded safely,
// withhold the rest of the stream rather than persist a suffix of a secret.
const commandOutputRecordLimit = 16 << 10

var (
	commandEscapeSequence = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\))")
	commandSensitiveKey   = regexp.MustCompile(`(?i)\b(?:[\w.-]+[-_.])?(?:api[-_]?key|(?:access[-_]?)?token|password|secret|authorization|proxy[-_]?authorization|set[-_]?cookie|cookie|credentials?|private[-_]?key)["']?[\t ]*[:=]`)
)

type Capture struct {
	mu               sync.Mutex
	emit             func(string, int, bool)
	kind             string
	summary          summary
	data             []byte
	redacted, closed bool
	line             []byte
	total            int
	inPrivateBlock   bool
	withhold         bool
	foldedSensitive  bool
	jsonDepth        int
	jsonQuoted       bool
	jsonEscaped      bool
}

func (w *Capture) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	size := len(p)
	if w.closed {
		return size, nil
	}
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
			w.redacted = true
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

func (w *Capture) publish(text string, omitted bool) {
	if text != "" {
		w.summary.add(text)
		if w.summary.bytes <= FileLimit {
			w.data = append(w.data, text...)
		} else {
			w.data = nil
		}
	}
	if w.emit != nil {
		w.emit(text, w.total, omitted)
	}
}

func (w *Capture) Finish() Log {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return Log{}
	}
	w.closed = true
	if len(w.line) > 0 && !w.withhold {
		w.flushLine()
	}
	complete := !w.withhold && !w.inPrivateBlock && w.jsonDepth == 0 && w.summary.bytes <= FileLimit
	var output string
	if w.summary.bytes > SummaryLimit {
		output = w.summary.render()
	} else {
		output = string(w.data)
	}
	log := Log{Report: Report{Output: output, Bytes: w.summary.bytes, TotalLines: w.summary.lines,
		Redacted: w.redacted, Truncated: w.summary.bytes > SummaryLimit || !complete, Complete: complete}, data: w.data}
	if complete && w.kind != "" {
		if compact := commandSummary(w.kind, w.data); compact != "" {
			log.Kind, log.Output, log.Truncated = w.kind, compact, true
		}
	}
	clear(w.line[:cap(w.line)])
	w.line = nil
	w.data = nil
	w.summary = summary{}
	w.emit = nil
	return log
}

func (w *Capture) flushLine() {
	raw := string(w.line)
	line := commandEscapeSequence.ReplaceAllString(strings.ToValidUTF8(raw, ""), "")
	w.line = w.line[:0]
	line = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, line)
	if raw != line {
		w.redacted = true
	}
	upper := strings.ToUpper(line)
	if w.inPrivateBlock || (strings.Contains(upper, "-----BEGIN ") && strings.Contains(upper, "PRIVATE KEY")) {
		if !w.inPrivateBlock {
			w.redacted = true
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
		w.redacted = true
		w.publish("[redacted credential record]\n", w.withhold)
		return
	}
	redacted := permissions.RedactAuditText(line)
	// The audit filter also canonicalizes JSON (including removing the record
	// delimiter). Only forward its sanitized encoding, never the input, and
	// keep withholding entire records containing any redaction or credential.
	if w.kind == "json" && redacted != line && len(redacted) > 0 && (redacted[0] == '{' || redacted[0] == '[') &&
		json.Valid([]byte(redacted)) && !strings.Contains(redacted, "[redacted]") &&
		!commandSensitiveKey.MatchString(redacted) && !strings.Contains(strings.ToLower(redacted), Prefix) &&
		!strings.Contains(strings.ToLower(line), Prefix) && !strings.Contains(line, `\u`) {
		if strings.HasSuffix(line, "\n") {
			redacted += "\n"
		}
		if len(redacted) <= commandOutputRecordLimit {
			w.redacted = w.redacted || redacted != line
			w.publish(redacted, false)
			return
		}
	}
	if redacted != line || strings.Contains(strings.ToLower(line), "btlog://") {
		w.redacted = true
		w.publish("[redacted command output]\n", false)
		return
	}
	w.publish(line, false)
}

// A JSON value can split a quoted or Unicode-escaped credential key/value
// across records. Do not publish partial structured documents. The bracket
// scanner keeps no document bytes and ignores delimiters in quoted strings.
func (w *Capture) withholdStructuredLine(line string) bool {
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
		w.redacted = true
		w.publish("[redacted multiline structured output]\n", false)
	}
	return true
}

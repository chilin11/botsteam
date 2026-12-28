// Package runlog retains only sanitized output, never a command verdict.
package runlog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	SummaryLimit = 16 << 10
	FileLimit    = 4 << 20
	RunLimit     = 16 << 20
	TotalLimit   = 64 << 20
	Prefix       = "btlog://"
)

type Report struct {
	Kind       string `json:"kind,omitempty"`
	Output     string `json:"output"`
	LogRef     string `json:"log_ref,omitempty"`
	TotalLines int    `json:"total_lines"`
	Bytes      int    `json:"bytes"`
	Complete   bool   `json:"complete"`
	Redacted   bool   `json:"redacted"`
	Truncated  bool   `json:"truncated"`
}

type Log struct {
	Report
	data []byte
}

var failure = regexp.MustCompile(`(?i)(?:\bFAIL(?:ED|URES?)?\b|\bAssertionError\b|\bpanic:|\bTraceback \(|\berror(?:\[E\d+\]| TS\d+)?:|\bTS\d{3,}:|[^\s:]+:\d+(?::\d+)?[: ]|\bthread .* panicked at)`)

type record struct {
	n    int
	text string
	cost int
}
type summary struct {
	bytes, lines                                    int
	head, frames, tail                              []record
	headBytes, frameBytes, tailBytes, through, hits int
	last                                            [2]record
}

func clip(s string, limit int, tail bool) string {
	if len(s) <= limit {
		return s
	}
	if tail {
		i := len(s) - limit + 3
		for i < len(s) && !utf8.RuneStart(s[i]) {
			i++
		}
		return "…" + s[i:]
	}
	i := limit - 3
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}

func numbered(n int, text string, limit int, tail bool) record {
	// JSON escaping (not rune count) determines the wire budget.
	for cut := limit - 32; ; cut /= 2 {
		label := fmt.Sprintf("%d: %s\n", n, strings.TrimSuffix(clip(text, cut, tail), "\n"))
		encoded, _ := json.Marshal(label)
		if len(encoded)-2 <= limit {
			return record{n, label, len(encoded) - 2}
		}
	}
}

func (s *summary) add(text string) {
	s.bytes += len(text)
	s.lines++
	line := numbered(s.lines, text, 2048, false)
	if s.headBytes < 2048 {
		s.headBytes += line.cost
		if s.headBytes <= 2048 {
			s.head = append(s.head, line)
		}
	}
	end := line
	if len(text) > 1900 {
		end = numbered(s.lines, text, 4096, true)
	}
	s.tail = append(s.tail, end)
	s.tailBytes += end.cost
	for s.tailBytes > 4096 && len(s.tail) > 0 {
		s.tailBytes -= s.tail[0].cost
		s.tail = s.tail[1:]
	}
	if s.hits < 32 && s.frameBytes < 9<<10 {
		if pos := failure.FindStringIndex(text); pos != nil {
			if pos[0] > 64 && len(text) > 300 {
				start := pos[0] - 64
				for !utf8.RuneStart(text[start]) {
					start++
				}
				line = numbered(s.lines, text[start:], 1700, false)
			}
			if s.lines > s.through+1 {
				s.hits++
			}
			s.through = s.lines + 2
			for _, prev := range s.last {
				s.frame(prev)
			}
		}
	}
	if s.lines <= s.through {
		s.frame(line)
	}
	s.last[0], s.last[1] = s.last[1], line
}
func (s *summary) frame(r record) {
	if r.n == 0 || len(s.frames) > 0 && s.frames[len(s.frames)-1].n >= r.n {
		return
	}
	cost := r.cost
	if len(s.frames) == 0 || r.n > s.frames[len(s.frames)-1].n+1 {
		cost += 48
	}
	if s.frameBytes+cost > 9<<10 {
		return
	}
	s.frames = append(s.frames, r)
	s.frameBytes += cost
}
func (s *summary) render() string {
	var b strings.Builder
	last := 0
	gap := func(n int) {
		if n > 0 {
			fmt.Fprintf(&b, "… %d lines omitted …\n", n)
		}
	}
	for _, group := range [][]record{s.head, s.frames, s.tail} {
		for _, r := range group {
			if r.n <= last {
				continue
			}
			gap(r.n - last - 1)
			b.WriteString(r.text)
			last = r.n
		}
	}
	gap(s.lines - last)
	return b.String()
}

package runlog

import (
	"bytes"
	"sync"
	"unicode"
	"unicode/utf8"
)

// SudoCapture quarantines output in bounded memory until the helper finishes
// all password challenges. It has no sink, preview or disk handle.
type SudoCapture struct {
	mu       sync.Mutex
	raw      []byte
	withheld bool
}

func (s *SudoCapture) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.withheld {
		if len(s.raw)+len(p) > FileLimit {
			clear(s.raw)
			s.raw = nil
			s.withheld = true
		} else {
			s.raw = append(s.raw, p...)
		}
	}
	return len(p), nil
}
func (s *SudoCapture) Finish(secrets []string, known bool) Log {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { clear(s.raw); s.raw = nil; s.withheld = true }()
	denied := Log{Report: Report{Output: "[sudo output withheld]", Redacted: true, Truncated: true}}
	if !known || s.withheld || len(secrets) > 16 {
		return denied
	}
	if len(secrets) > 0 && (!utf8.Valid(s.raw) || bytes.IndexFunc(s.raw, func(r rune) bool {
		return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
	}) >= 0) {
		return denied
	}
	budget := FileLimit * 2
	// Mark every match before removal so overlapping passwords cannot expose
	// fragments by changing the input of a subsequent replacement.
	mask := make([]bool, len(s.raw))
	for _, secret := range secrets {
		if secret == "" || len(secret) > 4096 {
			return denied
		}
		needle := []byte(secret)
		for start := 0; start < len(s.raw); {
			at := bytes.Index(s.raw[start:], needle)
			if at < 0 {
				break
			}
			at += start
			budget -= len(secret)
			if budget < 0 {
				return denied
			}
			for i := at; i < at+len(secret); i++ {
				mask[i] = true
			}
			start = at + 1
		}
	}
	c := NewCapture(nil)
	for i, hidden := range mask {
		if hidden {
			s.raw[i] = '*'
			c.redacted = true
		}
	}
	c.Write(s.raw)
	return c.Finish()
}

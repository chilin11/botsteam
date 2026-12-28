package patch

import "strings"

// ApplyToContent previews one Update or Move by source path. Use Plan for CAS
// validation of the complete snapshot set before publishing anything.
func (p *Patch) ApplyToContent(name, content string) (string, error) {
	for _, c := range p.changes {
		if c.OldPath == name && (c.Kind == Update || c.Kind == Move) {
			if err := checkText(content); err != nil {
				return "", err
			}
			return c.apply(content)
		}
	}
	return "", ErrPath
}

func lineText(raw string) string {
	if s, ok := strings.CutSuffix(raw, "\n"); ok {
		return strings.TrimSuffix(s, "\r")
	}
	return raw
}

// Bound repeated scans and long common prefixes on adversarial patches.
type search struct {
	raw    []string
	budget int
}

func (s *search) locate(from int, pattern []string, atEnd bool) (int, error) {
	last := len(s.raw) - len(pattern)
	if from > last {
		return 0, ErrNotFound
	}
	if atEnd {
		from = last
	}
	found := -1
candidate:
	for i := from; i <= last; i++ {
		for j, want := range pattern {
			got := lineText(s.raw[i+j])
			s.budget -= 1 + min(len(got), len(want))
			if s.budget < 0 {
				return 0, ErrLimit
			}
			if got != want {
				continue candidate
			}
		}
		if found >= 0 {
			return 0, ErrAmbiguous
		}
		found = i
	}
	if found < 0 {
		return 0, ErrNotFound
	}
	return found, nil
}

func (c change) apply(content string) (string, error) {
	if len(c.hunks) == 0 {
		return content, nil
	}
	s := search{raw: strings.SplitAfter(content, "\n"), budget: 64 << 20}
	if s.raw[len(s.raw)-1] == "" {
		s.raw = s.raw[:len(s.raw)-1]
	}
	newline := "\n"
	if len(s.raw) > 0 && strings.HasSuffix(s.raw[0], "\r\n") {
		newline = "\r\n"
	}
	var out strings.Builder
	cursor := 0
	// Delay the separator for inserted lines so a replacement at EOF can
	// preserve an unterminated last line regardless of +/- ordering.
	pending := false
	write := func(raw string) {
		if pending {
			out.WriteString(newline)
		}
		out.WriteString(raw)
		pending = !strings.HasSuffix(raw, "\n")
		if raw == "" {
			out.WriteString(newline)
			pending = false
		}
	}
	for _, h := range c.hunks {
		from := cursor
		if h.anchor != "" {
			pos, err := s.locate(cursor, []string{h.anchor}, false)
			if err != nil {
				return "", err
			}
			from = pos + 1
		}
		var pattern []string
		for _, line := range h.lines {
			if line[0] != '+' {
				pattern = append(pattern, line[1:])
			}
		}
		start, err := s.locate(from, pattern, h.eof)
		if err != nil {
			return "", err
		}
		for _, raw := range s.raw[cursor:start] {
			write(raw)
		}
		cursor = start
		for _, line := range h.lines {
			switch line[0] {
			case ' ':
				write(s.raw[cursor])
				cursor++
			case '-':
				cursor++
			case '+':
				write(line[1:])
			}
		}
	}
	for _, raw := range s.raw[cursor:] {
		write(raw)
	}
	if pending && (content == "" || strings.HasSuffix(content, "\n")) {
		out.WriteString(newline)
	}
	if out.Len() > MaxFileBytes {
		return "", ErrLimit
	}
	return out.String(), nil
}

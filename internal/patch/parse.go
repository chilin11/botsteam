package patch

import (
	"sort"
	"strings"
)

const (
	begin  = "*** Begin Patch"
	end    = "*** End Patch"
	add    = "*** Add File: "
	update = "*** Update File: "
	move   = "*** Move to: "
	del    = "*** Delete File: "
	eof    = "*** End of File"
)

type hunk struct {
	anchor string
	lines  []string
	eof    bool
}

// Parse validates the entire patch and its exact expected_versions set before I/O.
func Parse(text string, expected []ExpectedVersion) (*Patch, error) {
	if len(text) > MaxPatchBytes || len(expected) > MaxPaths {
		return nil, ErrLimit
	}
	if err := checkText(text); err != nil {
		return nil, err
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.ContainsRune(text, '\r') {
		return nil, ErrSyntax
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 3 || lines[0] != begin || lines[len(lines)-1] != end {
		return nil, ErrSyntax
	}
	lines = lines[1 : len(lines)-1]
	p := &Patch{versions: make(map[string]string)}
	for len(lines) > 0 {
		header := lines[0]
		lines = lines[1:]
		var c change
		switch {
		case strings.HasPrefix(header, add):
			c.Kind = Add
			c.NewPath = strings.TrimPrefix(header, add)
		case strings.HasPrefix(header, del):
			c.Kind = Delete
			c.OldPath = strings.TrimPrefix(header, del)
		case strings.HasPrefix(header, update):
			c.Kind = Update
			c.OldPath = strings.TrimPrefix(header, update)
			c.NewPath = c.OldPath
			if len(lines) > 0 && strings.HasPrefix(lines[0], move) {
				c.Kind = Move
				c.NewPath = strings.TrimPrefix(lines[0], move)
				lines = lines[1:]
			}
		default:
			return nil, ErrSyntax
		}
		if err := p.register(c.key(), c.Kind == Add); err != nil {
			return nil, err
		}
		if c.Kind == Move {
			if err := p.register(c.NewPath, true); err != nil {
				return nil, err
			}
		}
		n := 0
		for n < len(lines) && (lines[n] == eof || !strings.HasPrefix(lines[n], "*** ")) {
			n++
		}
		body := lines[:n]
		lines = lines[n:]
		switch c.Kind {
		case Delete:
			if n != 0 {
				return nil, ErrSyntax
			}
		case Add:
			var out strings.Builder
			for _, line := range body {
				if !strings.HasPrefix(line, "+") {
					return nil, ErrSyntax
				}
				out.WriteString(line[1:])
				out.WriteByte('\n')
			}
			c.Content = out.String()
		default:
			if n == 0 && c.Kind == Update {
				return nil, ErrSyntax
			}
			hunks, err := parseHunks(body)
			if err != nil {
				return nil, err
			}
			c.hunks = hunks
		}
		p.changes = append(p.changes, c)
	}
	if err := p.bind(expected); err != nil {
		return nil, err
	}
	sort.Slice(p.changes, func(i, j int) bool { return p.changes[i].key() < p.changes[j].key() })
	return p, nil
}

func parseHunks(body []string) ([]hunk, error) {
	var hunks []hunk
	for len(body) > 0 {
		var h hunk
		if body[0] == "@@" {
			body = body[1:]
		} else if strings.HasPrefix(body[0], "@@ ") {
			h.anchor = body[0][3:]
			if h.anchor == "" {
				return nil, ErrSyntax
			}
			body = body[1:]
		}
		changed := false
		for len(body) > 0 && !strings.HasPrefix(body[0], "@@") {
			line := body[0]
			body = body[1:]
			if line == eof {
				if len(body) != 0 {
					return nil, ErrSyntax
				}
				h.eof = true
				break
			}
			if line == "" {
				line = " "
			}
			switch line[0] {
			case '+', '-':
				changed = true
			case ' ':
			default:
				return nil, ErrSyntax
			}
			h.lines = append(h.lines, line)
		}
		if !changed {
			return nil, ErrSyntax
		}
		hunks = append(hunks, h)
	}
	return hunks, nil
}

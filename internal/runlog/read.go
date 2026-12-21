package runlog

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

type Line struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}
type Page struct {
	Lines      []Line `json:"lines"`
	TotalLines int    `json:"total_lines"`
	NextOffset int    `json:"next_offset,omitempty"`
	Truncated  bool   `json:"truncated"`
}
type Query struct {
	Pattern    string `json:"pattern"`
	Literal    bool   `json:"literal"`
	IgnoreCase bool   `json:"ignore_case"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
}

func (m *Manager) ReadLines(ctx context.Context, o Owner, ref string, offset, limit int) (Page, error) {
	return m.page(ctx, o, ref, offset, limit, nil)
}
func (m *Manager) Grep(ctx context.Context, o Owner, ref string, q Query) (Page, error) {
	if q.Pattern == "" || len(q.Pattern) > 1000 {
		return Page{}, ErrUnavailable
	}
	expr := q.Pattern
	if q.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if q.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return Page{}, ErrUnavailable
	}
	return m.page(ctx, o, ref, q.Offset, q.Limit, re)
}
func (m *Manager) page(ctx context.Context, o Owner, ref string, offset, limit int, re *regexp.Regexp) (Page, error) {
	if ctx.Err() != nil || !strings.HasPrefix(ref, Prefix) || len(ref) != len(Prefix)+48 || offset < 0 || limit < 0 || limit > 2000 {
		return Page{}, ErrUnavailable
	}
	if offset == 0 {
		offset = 1
	}
	if limit == 0 {
		limit = 100
	}
	r := m.lookup(o)
	if r == nil {
		return Page{}, ErrUnavailable
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := r.load(ref)
	if err != nil {
		return Page{}, err
	}
	out := Page{Lines: []Line{}, TotalLines: bytes.Count(data, []byte{'\n'})}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		out.TotalLines++
	}
	budget := (100 << 10) - 128 // one fully escaped 16 KiB record must always fit
	for n := 1; len(data) > 0; n++ {
		if !r.active() || ctx.Err() != nil {
			return Page{}, ErrUnavailable
		}
		line, rest, _ := bytes.Cut(data, []byte{'\n'})
		data = rest
		if n < offset || (re != nil && !re.Match(line)) {
			continue
		}
		item := Line{n, string(line)}
		encoded, _ := json.Marshal(item)
		if len(out.Lines) >= limit || len(encoded)+1 > budget {
			out.Truncated = true
			out.NextOffset = n
			break
		}
		budget -= len(encoded) + 1
		out.Lines = append(out.Lines, item)
	}
	if !r.active() || ctx.Err() != nil {
		return Page{}, ErrUnavailable
	}
	return out, nil
}

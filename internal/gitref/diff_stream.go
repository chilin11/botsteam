package gitref

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

const (
	maxDiffBytes = 32 << 20
	maxDiffField = 64 << 10
	maxDiffFiles = 100000
)

var errDiff = errors.New("inconsistent git diff")

type nulStream struct {
	field   []byte
	total   int
	err     error
	consume func(string) error
}

func (s *nulStream) Write(p []byte) (int, error) {
	n := len(p)
	s.total += n
	if s.total > maxDiffBytes {
		s.err = ErrTooLarge
		return 0, s.err
	}
	for len(p) > 0 {
		part, rest, end := bytes.Cut(p, []byte{0})
		if len(s.field)+len(part) > maxDiffField {
			s.err = ErrTooLarge
			return 0, s.err
		}
		s.field = append(s.field, part...)
		if end {
			if s.err = s.consume(string(s.field)); s.err != nil {
				return 0, s.err
			}
			s.field = s.field[:0]
		}
		p = rest
	}
	return n, nil
}

func scanGit(ctx context.Context, dir string, consume func(string) error, args ...string) error {
	stream := &nulStream{consume: consume}
	err := gitOutput(ctx, dir, nil, nil, stream, args...)
	if stream.err != nil {
		return stream.err
	}
	if err == nil && len(stream.field) != 0 {
		return errDiff
	}
	return err
}

// A single Git invocation emits raw header/path pairs, then numstat records
// in the same order. Do not pair results from two different live workspaces.
func diffChanges(ctx context.Context, dir string, args ...string) ([]ReviewChange, error) {
	var changes []ReviewChange
	var pending *ReviewChange
	pos := 0
	consume := func(field string) error {
		if field == "" {
			return errDiff
		}
		if pending != nil {
			pending.Path = field
			pending = nil
			return nil
		}
		if field[0] == ':' {
			if len(changes) >= maxDiffFiles {
				return ErrTooLarge
			}
			meta := strings.Fields(field[1:])
			if pos != 0 || len(meta) != 5 {
				return errDiff
			}
			c := ReviewChange{
				ChangeSummary: ChangeSummary{Status: "modified"},
				Before:        ReviewBlob{OID: meta[2], Mode: meta[0], Exists: meta[0] != "000000"},
				After:         ReviewBlob{OID: meta[3], Mode: meta[1], Exists: meta[1] != "000000"},
			}
			switch meta[4] {
			case "A":
				c.Status = "added"
			case "D":
				c.Status = "deleted"
			}
			changes = append(changes, c)
			pending = &changes[len(changes)-1]
			return nil
		}
		add, rest, ok := strings.Cut(field, "\t")
		del, path, ok2 := strings.Cut(rest, "\t")
		if !ok || !ok2 || pos >= len(changes) || path != changes[pos].Path {
			return errDiff
		}
		c := &changes[pos]
		pos++
		c.Binary = add == "-" && del == "-"
		if !c.Binary {
			var err error
			if c.Additions, err = strconv.Atoi(add); err != nil {
				return errDiff
			}
			if c.Deletions, err = strconv.Atoi(del); err != nil {
				return errDiff
			}
		}
		return nil
	}
	flags := []string{args[0], "--no-ext-diff", "--no-textconv", "--no-renames", "--no-abbrev", "--raw", "--numstat", "-z"}
	if err := scanGit(ctx, dir, consume, append(flags, args[1:]...)...); err != nil {
		return nil, err
	}
	if pending != nil || pos != len(changes) {
		return nil, errDiff
	}
	return changes, nil
}

func summaries(ctx context.Context, dir string, args ...string) ([]ChangeSummary, error) {
	changes, err := diffChanges(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	out := make([]ChangeSummary, len(changes))
	for i, c := range changes {
		out[i] = c.ChangeSummary
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

package engine

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type memoryReference struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}

type memoryPart struct {
	Field  string `json:"field"`
	Offset int    `json:"offset"` // UTF-8 byte offset within this field
	Text   string `json:"text"`
}

type memoryPage struct {
	recalledMemory
	Parts      []memoryPart `json:"parts"`
	NextCursor string       `json:"next_cursor,omitempty"`
	Done       bool         `json:"done"`
}

type memoryPosition struct{ field, offset int }

var (
	errMemoryCursor   = errors.New("invalid memory cursor; start with ref only")
	errMemoryArgs     = errors.New("invalid memory search arguments; use a query or a ref with a positive revision")
	errMemoryQuery    = errors.New("specific query of 1-1024 bytes required")
	errMemoryRef      = errors.New("memory ref requires an id and positive revision")
	errMemoryChanged  = errors.New("memory changed; discard partial text and search again")
	errMemoryPageSize = errors.New("memory detail metadata exceeds the page budget")
)

// A cursor describes a location, never a capability. It is bound to the
// revision to prevent accidental splicing; the store authorizes every page.
func memoryCursor(ref memoryReference, pos memoryPosition) string {
	key := sha256.Sum256([]byte(ref.ID + "\x00" + strconv.Itoa(ref.Revision)))
	var b [17]byte
	copy(b[:], key[:12])
	b[12] = byte(pos.field)
	binary.BigEndian.PutUint32(b[13:], uint32(pos.offset))
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func packMemoryPage(row recalledMemory, cursor string) (memoryPage, error) {
	ref := memoryReference{row.ID, row.Revision}
	fields := [...]memoryPart{{Field: "title", Text: row.Title}, {Field: "content", Text: row.Content}, {Field: "evidence", Text: row.Evidence}}
	row.Title, row.Content, row.Evidence = "", "", ""
	row.Representation = "parts"
	page := memoryPage{recalledMemory: row, Parts: []memoryPart{}}
	pos := memoryPosition{}
	if cursor != "" {
		if len(cursor) != base64.RawURLEncoding.EncodedLen(17) {
			return page, errMemoryCursor
		}
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(b) != 17 {
			return page, errMemoryCursor
		}
		pos = memoryPosition{int(b[12]), int(binary.BigEndian.Uint32(b[13:]))}
		if pos.field >= len(fields) || pos.offset < 0 || pos.offset >= len(fields[pos.field].Text) || !utf8.RuneStart(fields[pos.field].Text[pos.offset]) || cursor != memoryCursor(ref, pos) {
			return page, errMemoryCursor
		}
	}
	advance := func(pos memoryPosition, n int) memoryPosition {
		pos.offset += n
		for pos.field < len(fields) && pos.offset >= len(fields[pos.field].Text) {
			pos = memoryPosition{field: pos.field + 1}
		}
		return pos
	}
	for pos = advance(pos, 0); pos.field < len(fields); {
		text := fields[pos.field].Text[pos.offset:]
		ends := make([]int, 0, len(text)+1)
		for i := range text {
			if i > 0 {
				ends = append(ends, i)
			}
		}
		ends = append(ends, len(text))
		// Test the actual escaped array. Use a non-final cursor for the
		// monotone search, but try the whole field first (done saves bytes).
		build := func(n int, final bool) memoryPage {
			c := page
			c.Parts = append(c.Parts, memoryPart{Field: fields[pos.field].Field, Offset: pos.offset, Text: text[:n]})
			next := advance(pos, n)
			c.Done = final && next.field == len(fields)
			c.NextCursor = ""
			if !c.Done {
				c.NextCursor = memoryCursor(ref, next)
			}
			return c
		}
		fits := func(c memoryPage) bool {
			wire, _ := json.Marshal([1]memoryPage{c})
			return len(wire) <= knowledgeBudget
		}
		if c := build(len(text), true); fits(c) {
			page, pos = c, advance(pos, len(text))
			continue
		}
		lo, hi := 0, len(ends)-1
		for lo < hi {
			mid := (lo + hi) / 2
			if fits(build(ends[mid], false)) {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo > 0 {
			return build(ends[lo-1], true), nil
		}
		if len(page.Parts) == 0 {
			return page, errMemoryPageSize
		}
		return page, nil
	}
	return page, nil
}

func (e *Engine) readMemoryPage(ctx context.Context, t *core.Task, ref memoryReference, cursor string) (any, error) {
	if ref.ID == "" || len(ref.ID) > 128 || ref.Revision < 1 {
		return nil, errMemoryRef
	}
	m, err := e.store.ReadTaskMemory(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID, ref.ID, ref.Revision)
	if errors.Is(err, store.ErrMemoryConflict) {
		return nil, errMemoryChanged
	}
	if err != nil {
		return nil, err
	}
	row, _ := memoryForRecall(*m, t, nil)
	if row.ProjectID != "" { // memoryForRecall omits the current project
		row.LearnedIn = e.memoryProjectName(ctx, row.ProjectID)
	}
	current, err := e.taskMemoryEnvironment(ctx, t)
	if err != nil {
		return nil, err
	}
	row.Applicability = memoryApplicability(m.SourceEnvironment, current)
	page, err := packMemoryPage(row, cursor)
	if err != nil {
		return nil, err
	}
	// Authored metadata is useful when correcting a saved conclusion. Never
	// change field order, page boundaries or legacy cursor offsets to fit it.
	if cursor == "" && m.Summary != "" {
		withSummary := page
		withSummary.Summary, withSummary.SummarySource = m.Summary, "authored"
		if b, err := json.Marshal([1]memoryPage{withSummary}); err == nil && len(b) <= knowledgeBudget {
			page = withSummary
		}
	}
	return []memoryPage{page}, nil
}

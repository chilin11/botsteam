// Package readbatch plans bounded model-only reads. The executor owns workspace
// identity, Run permissions and application data directory checks.
package readbatch

import (
	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxFiles      = 16
	MaxRanges     = 16
	MaxFileBytes  = 512 << 10
	DefaultBudget = 64 << 10
	DefaultLines  = 200
)

var (
	ErrRequest = errors.New("invalid read batch")
	ErrBudget  = errors.New("read batch metadata exceeds budget")
)

type Request struct {
	Files []FileSpec `json:"files"`
	Force bool       `json:"force,omitempty"`
}
type FileSpec struct {
	Path   string  `json:"path"`
	Ranges []Range `json:"ranges,omitempty"`
}

// Range is a 1-based inclusive pair, encoded as [start,end].
type Range [2]int

func (r *Range) UnmarshalJSON(data []byte) error {
	var pair []int
	if json.Unmarshal(data, &pair) != nil || len(pair) != 2 {
		return ErrRequest
	}
	*r = Range(pair)
	return nil
}

type Response struct {
	Items     []ItemResult `json:"items"`
	Truncated bool         `json:"truncated"`
	Bytes     int          `json:"bytes"`
}
type ItemResult struct {
	Index         int         `json:"index"`
	Path          string      `json:"path"`
	Status        string      `json:"status"`
	Version       string      `json:"version,omitempty"`
	TotalLines    int         `json:"total_lines"`
	Ranges        []TextRange `json:"ranges"`
	Truncated     bool        `json:"truncated"`
	NextRange     *Range      `json:"next_range,omitempty"`
	ErrorCode     string      `json:"error_code,omitempty"`
	WriteConflict string      `json:"write_conflict,omitempty"`
	Sources       []Source    `json:"sources,omitempty"`
	OldVersion    string      `json:"old_version,omitempty"`
	Diff          string      `json:"diff,omitempty"`
}
type TextRange struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

func Version(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func Normalize(ranges []Range) ([]Range, error) {
	if ranges == nil {
		return []Range{{1, DefaultLines}}, nil
	}
	if len(ranges) == 0 || len(ranges) > MaxRanges {
		return nil, ErrRequest
	}
	for _, r := range ranges {
		if r[0] < 1 || r[1] < r[0] {
			return nil, ErrRequest
		}
	}
	return merge(slices.Clone(ranges)), nil
}

func merge(rs []Range) []Range {
	slices.SortFunc(rs, func(a, b Range) int { return a[0] - b[0] })
	out := rs[:0]
	for _, r := range rs {
		n := len(out)
		if n == 0 || r[0]-1 > out[n-1][1] {
			out = append(out, r)
		} else {
			out[n-1][1] = max(out[n-1][1], r[1])
		}
	}
	return out
}

func validPath(name string) bool {
	return len(name) <= 4096 && fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:\x00\r\n") && filepath.IsLocal(name) && permissions.ClassifyPath(name) == permissions.PathNormal
}

// Reader must authorize the path and return a stable snapshot of a regular file.
type Reader func(path string) ([]byte, error)

// ReadRegular reads beneath an already authorized root, pinning each directory
// before descending so a link substitution cannot redirect subsequent opens.
func ReadRegular(root *os.Root, name string) ([]byte, error) {
	if root == nil || !validPath(name) {
		return nil, fs.ErrPermission
	}
	dir := root
	defer func() {
		if dir != root {
			dir.Close()
		}
	}()
	for {
		part, rest, more := strings.Cut(name, "/")
		if !more {
			break
		}
		before, err := dir.Lstat(part)
		if err != nil {
			return nil, err
		}
		if !before.IsDir() {
			return nil, fs.ErrPermission
		}
		child, err := dir.OpenRoot(part)
		if err != nil {
			return nil, err
		}
		if dir != root {
			dir.Close()
		}
		dir = child
		after, err := dir.Stat(".")
		if err != nil || !os.SameFile(before, after) {
			return nil, fs.ErrPermission
		}
		name = rest
	}
	f, err := safefile.OpenRegular(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if code := validate(raw); code != "" {
		return nil, fileError(code)
	}
	return raw, nil
}

type fileError string

func (e fileError) Error() string { return string(e) }
func validate(raw []byte) string {
	if len(raw) > MaxFileBytes {
		return "too_large"
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "not_text"
	}
	return ""
}

type snapshot struct {
	text, version, code string
	lines               int
}

func load(read Reader, path string) snapshot {
	raw, err := read(path)
	if err != nil {
		code := "read_failed"
		switch {
		case errors.Is(err, fs.ErrNotExist):
			code = "not_found"
		case errors.Is(err, fs.ErrPermission):
			code = "denied"
		case err == fileError("too_large"), err == fileError("not_text"):
			code = err.Error()
		}
		return snapshot{code: code}
	}
	if code := validate(raw); code != "" {
		return snapshot{code: code}
	}
	text := string(raw)
	return snapshot{text: text, version: Version(raw), lines: lineCount(text)}
}
func lineCount(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// take returns the first n lines with original line endings intact.
func take(text string, n int) string {
	end := 0
	for ; n > 0; n-- {
		i := strings.IndexByte(text[end:], '\n')
		if i < 0 {
			return text
		}
		end += i + 1
	}
	return text[:end]
}

func prepare(i int, spec FileSpec, rs []Range, s snapshot) ItemResult {
	item := ItemResult{Index: i, Path: spec.Path, Status: "error", ErrorCode: s.code, Ranges: []TextRange{}}
	if s.code != "" {
		return item
	}
	item.Status = "ok"
	item.Version = s.version
	item.TotalLines = s.lines
	offset, line := 0, 1
	for _, r := range rs {
		if r[0] > s.lines {
			break
		}
		end := min(s.lines, r[1])
		offset += len(take(s.text[offset:], r[0]-line))
		text := take(s.text[offset:], end-r[0]+1)
		item.Ranges = append(item.Ranges, TextRange{r[0], end, text})
		offset += len(text)
		line = end + 1
	}
	if spec.Ranges == nil && s.lines > DefaultLines {
		item.Truncated = true
		item.NextRange = &Range{DefaultLines + 1, min(DefaultLines*2, s.lines)}
	}
	return item
}

// Execute reads each distinct path once. Zero budget selects DefaultBudget.
// Force is consumed by Cache.Evaluate, never used to bypass a filesystem check.
func Execute(req Request, read Reader, budget int) (Response, error) {
	if len(req.Files) == 0 || len(req.Files) > MaxFiles || read == nil {
		return Response{}, ErrRequest
	}
	plans := make([][]Range, len(req.Files))
	for i, spec := range req.Files {
		rs, err := Normalize(spec.Ranges)
		if err != nil {
			return Response{}, err
		}
		plans[i] = rs
	}
	seen := map[string]snapshot{}
	resp := Response{Items: make([]ItemResult, len(req.Files))}
	for i, spec := range req.Files {
		s, ok := seen[spec.Path]
		if !validPath(spec.Path) {
			spec.Path = ""
			s = snapshot{code: "denied"}
		} else if !ok {
			s = load(read, spec.Path)
			seen[spec.Path] = s
		}
		resp.Items[i] = prepare(i, spec, plans[i], s)
	}
	return fit(resp, budget)
}

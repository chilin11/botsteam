package docreader

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

var errMissingPart = errors.New("document part is missing")

// archive is an OOXML package: a zip whose parts are read on demand under a
// per-part and a per-call decompression budget.
type archive struct {
	files     map[string]*zip.File
	remaining int64
}

// partKey normalizes a part name; OPC part names are case-insensitive.
func partKey(name string) string {
	return strings.ToLower(strings.TrimLeft(strings.ReplaceAll(name, "\\", "/"), "/"))
}

func openArchive(file io.ReaderAt, size int64, format string) (*archive, error) {
	if tooManyEntries(file, size) {
		return nil, errors.New("document has too many parts")
	}
	reader, err := zip.NewReader(file, size)
	if reader == nil || err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, fmt.Errorf("file is not a valid .%s document (not a readable zip archive)", format)
	}
	if len(reader.File) > maxZipEntries {
		return nil, errors.New("document has too many parts")
	}
	a := &archive{files: make(map[string]*zip.File, len(reader.File)), remaining: maxTotalBytes}
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		if key := partKey(entry.Name); a.files[key] == nil {
			a.files[key] = entry
		}
	}
	return a, nil
}

// tooManyEntries walks the central directory without materializing it, so a
// crafted archive is rejected before zip.NewReader allocates one record per
// entry. Anything it cannot parse is left to zip.NewReader and the count
// check that follows it.
func tooManyEntries(file io.ReaderAt, size int64) bool {
	const endLen, headerLen = 22, 46
	tail := min(size, int64(endLen+65535))
	if tail < endLen {
		return false
	}
	buf := make([]byte, tail)
	if n, _ := file.ReadAt(buf, size-tail); int64(n) != tail {
		return false
	}
	i := bytes.LastIndex(buf[:len(buf)-endLen+4], []byte("PK\x05\x06"))
	if i < 0 {
		return false
	}
	end := size - tail + int64(i)
	dirSize := int64(binary.LittleEndian.Uint32(buf[i+12:]))
	dirOffset := int64(binary.LittleEndian.Uint32(buf[i+16:]))
	var header [headerLen]byte
	for _, start := range []int64{dirOffset, end - dirSize} {
		if start < 0 || start >= end {
			continue
		}
		if n, _ := file.ReadAt(header[:4], start); n != 4 || string(header[:4]) != "PK\x01\x02" {
			continue
		}
		reader := bufio.NewReaderSize(io.NewSectionReader(file, start, size-start), 64<<10)
		for count := 0; ; {
			if _, err := io.ReadFull(reader, header[:]); err != nil || string(header[:4]) != "PK\x01\x02" {
				return false
			}
			if count++; count > maxZipEntries {
				return true
			}
			variable := int(binary.LittleEndian.Uint16(header[28:])) + int(binary.LittleEndian.Uint16(header[30:])) + int(binary.LittleEndian.Uint16(header[32:]))
			if _, err := reader.Discard(variable); err != nil {
				return false
			}
		}
	}
	return false
}

func (a *archive) has(name string) bool { return a.files[partKey(name)] != nil }

// partReader enforces the per-part cap and the per-call budget while reading.
type partReader struct {
	a       *archive
	source  io.ReadCloser
	limited io.Reader
	read    int64
}

func (p *partReader) Read(buf []byte) (int, error) {
	n, err := p.limited.Read(buf)
	p.read += int64(n)
	p.a.remaining -= int64(n)
	if p.read > maxPartBytes || p.a.remaining < 0 {
		return 0, errTooLarge
	}
	return n, err
}

func (p *partReader) Close() error { return p.source.Close() }

func (a *archive) open(name string) (io.ReadCloser, error) {
	entry := a.files[partKey(name)]
	if entry == nil {
		return nil, errMissingPart
	}
	if entry.UncompressedSize64 > uint64(maxPartBytes) || entry.UncompressedSize64 > uint64(max(0, a.remaining)) {
		return nil, errTooLarge
	}
	source, err := entry.Open()
	if err != nil {
		return nil, partErr(name, err)
	}
	return &partReader{a: a, source: source, limited: io.LimitReader(source, maxPartBytes+1)}, nil
}

// xmlPart streams the tokens of one part.
type xmlPart struct {
	name    string
	decoder *xml.Decoder
	closer  io.Closer
}

func (a *archive) xml(name string) (*xmlPart, error) {
	reader, err := a.open(name)
	if err != nil {
		return nil, err
	}
	return &xmlPart{name: name, decoder: xml.NewDecoder(reader), closer: reader}, nil
}

// next returns a nil token at the end of the part.
func (p *xmlPart) next() (xml.Token, error) {
	token, err := p.decoder.Token()
	if err == io.EOF {
		return nil, nil
	}
	if err != nil {
		return nil, partErr(p.name, err)
	}
	return token, nil
}

// skip consumes the rest of the element whose start tag was just read.
func (p *xmlPart) skip() error {
	if err := p.decoder.Skip(); err != nil {
		return partErr(p.name, err)
	}
	return nil
}

func (p *xmlPart) close() { p.closer.Close() }

// partErr hides parser and zip details: they can quote document content.
func partErr(_ string, err error) error {
	if errors.Is(err, errTooLarge) {
		return errTooLarge
	}
	return errors.New("document is corrupt or contains invalid XML")
}

type relation struct {
	id     string
	kind   string // last segment of the relationship type, e.g. "worksheet"
	target string // package-relative part name
}

// relations reads the relationships of a part ("" is the package itself).
// A missing relationship part is not an error.
func (a *archive) relations(part string) ([]relation, error) {
	name := "_rels/.rels"
	if part != "" {
		name = path.Join(path.Dir(part), "_rels", path.Base(part)+".rels")
	}
	if !a.has(name) {
		return nil, nil
	}
	p, err := a.xml(name)
	if err != nil {
		return nil, err
	}
	defer p.close()
	var out []relation
	for {
		token, err := p.next()
		if err != nil || token == nil {
			return out, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" || strings.EqualFold(attr(start, "TargetMode"), "External") {
			continue
		}
		kind := attr(start, "Type")
		kind = kind[strings.LastIndex(kind, "/")+1:]
		out = append(out, relation{id: attr(start, "Id"), kind: kind, target: resolveTarget(part, attr(start, "Target"))})
	}
}

func resolveTarget(part, target string) string {
	target = strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(target, "/") {
		return strings.TrimLeft(path.Clean(target), "/")
	}
	return path.Join(path.Dir(part), target)
}

func related(relations []relation, kind string) []string {
	var out []string
	for _, r := range relations {
		if r.kind == kind {
			out = append(out, r.target)
		}
	}
	return out
}

func attr(start xml.StartElement, local string) string {
	for _, a := range start.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// attrNS returns a namespaced attribute such as r:id, which may share its
// local name with an unqualified one.
func attrNS(start xml.StartElement, local string) string {
	for _, a := range start.Attr {
		if a.Name.Local == local && a.Name.Space != "" {
			return a.Value
		}
	}
	return ""
}

func truthy(value string) bool {
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "on")
}

// textBuf accumulates extracted text up to maxTextRunes.
type textBuf struct {
	b      strings.Builder
	runes  int
	capped bool
}

func (t *textBuf) write(s string) {
	if t.capped {
		return
	}
	n := utf8.RuneCountInString(s)
	if room := maxTextRunes - t.runes; n > room {
		s, n, t.capped = s[:runeIndex(s, room)], room, true
	}
	t.b.WriteString(s)
	t.runes += n
}

// runeIndex is the byte offset just after the first n runes of s.
func runeIndex(s string, n int) int {
	if n <= 0 {
		return 0
	}
	seen := 0
	for i := range s {
		if seen == n {
			return i
		}
		seen++
	}
	return len(s)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return s[:runeIndex(s, n-1)] + "…"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

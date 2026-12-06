package store

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/officialplugins/docreader"
)

// validAttachmentName accepts one plain filename; it is reused as the
// workspace copy's name, so no separators, dot names or control characters.
func validAttachmentName(name string) bool {
	return name != "" && len(name) <= 255 && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:") && name != "." && name != ".." &&
		strings.IndexFunc(name, unicode.IsControl) < 0 && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ")
}

// classifyAttachment accepts any file. Known formats small enough are also
// understood (vision / extracted text); everything else is an opaque "file"
// that only reaches the Bot as its workspace copy. data is nil above the
// inline limit, so large files are never loaded into memory here.
func classifyAttachment(name string, size int64, data []byte) (core.Attachment, string) {
	if data != nil {
		if a, text, err := validateAttachment(name, data); err == nil {
			return a, text
		}
	}
	return core.Attachment{Name: name, Size: size, Kind: "file", MIMEType: "application/octet-stream"}, ""
}

// validateAttachment never trusts a browser MIME header or a filename alone.
func validateAttachment(name string, data []byte) (core.Attachment, string, error) {
	a := core.Attachment{Name: name, Size: int64(len(data))}
	fail := func(msg string) (core.Attachment, string, error) { return a, "", errors.New(msg) }
	if !validAttachmentName(name) {
		return fail("attachment name must be a plain filename of at most 255 UTF-8 bytes")
	}
	if len(data) == 0 || len(data) > core.MaxAttachmentInlineBytes {
		return fail("attachment too large to read inline")
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".png", ".jpg", ".jpeg":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		want := "png"
		if ext != ".png" {
			want = "jpeg"
		}
		if err != nil || format != want || !attachmentDimensions(cfg.Width, cfg.Height) {
			return fail("invalid image or image exceeds 16 megapixels / 8192 pixels per side")
		}
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			return fail("invalid image content")
		}
		a.Kind, a.MIMEType = "image", "image/"+format
	case ".webp":
		if !validAttachmentWebP(data) {
			return fail("invalid or animated WebP; use a static PNG/JPEG/WebP within 16 megapixels")
		}
		a.Kind, a.MIMEType = "image", "image/webp"
	case ".txt", ".md", ".csv", ".tsv", ".json", ".yaml", ".yml", ".log", ".xml":
		if len(data) > core.MaxAttachmentTextBytes {
			return fail("text attachment exceeds 128 KiB; split the file (no text is truncated)")
		}
		if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
			return fail("text attachment must contain plain UTF-8 text without binary controls")
		}
		a.Kind, a.MIMEType = "text", "text/plain; charset=utf-8"
		return a, string(data), nil
	case ".docx", ".xlsx", ".pptx":
		text, err := docreader.ExtractAttachment(data, ext[1:], core.MaxAttachmentTextBytes)
		if err != nil {
			return a, "", err
		}
		suffix := map[string]string{".docx": "wordprocessingml.document", ".xlsx": "spreadsheetml.sheet", ".pptx": "presentationml.presentation"}[ext]
		a.Kind, a.MIMEType = "document", "application/vnd.openxmlformats-officedocument."+suffix
		return a, text, nil
	default:
		return fail("unsupported attachment; use PNG, JPEG, static WebP, UTF-8 text (.txt/.md/.csv/.tsv/.json/.yaml/.yml/.log/.xml), DOCX, XLSX or PPTX; PDF, archives and executables cannot be read")
	}
	if len(data) > core.MaxAttachmentImageBytes {
		return fail("image exceeds 4 MiB Pi input budget; resize it before uploading")
	}
	return a, "", nil
}

func attachmentDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && int64(w)*int64(h) <= 16_000_000
}

// WebP is sent unchanged to Pi's image decoder. Validate its bounded RIFF
// structure, static codec headers and dimensions; never accept SVG/HTML or an
// animation disguised by a MIME header. No untrusted external decoder executes.
func validAttachmentWebP(b []byte) bool {
	if len(b) < 20 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" || uint64(binary.LittleEndian.Uint32(b[4:8]))+8 != uint64(len(b)) {
		return false
	}
	seen := false
	for off := 12; off < len(b); {
		if len(b)-off < 8 {
			return false
		}
		kind := string(b[off : off+4])
		n := uint64(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		off += 8
		if n > uint64(len(b)-off) {
			return false
		}
		p := b[off : off+int(n)]
		switch kind {
		case "ANIM", "ANMF":
			return false
		case "VP8X":
			if len(p) != 10 || p[0]&2 != 0 {
				return false
			}
			w := 1 + int(p[4]) + int(p[5])<<8 + int(p[6])<<16
			h := 1 + int(p[7]) + int(p[8])<<8 + int(p[9])<<16
			if !attachmentDimensions(w, h) {
				return false
			}
		case "VP8 ":
			if seen || len(p) < 11 || p[0]&1 != 0 || !bytes.Equal(p[3:6], []byte{0x9d, 0x01, 0x2a}) {
				return false
			}
			if !attachmentDimensions(int(binary.LittleEndian.Uint16(p[6:8])&0x3fff), int(binary.LittleEndian.Uint16(p[8:10])&0x3fff)) {
				return false
			}
			seen = true
		case "VP8L":
			if seen || len(p) < 6 || p[0] != 0x2f {
				return false
			}
			bits := binary.LittleEndian.Uint32(p[1:5])
			if bits>>29 != 0 || !attachmentDimensions(int(bits&0x3fff)+1, int((bits>>14)&0x3fff)+1) {
				return false
			}
			seen = true
		case "ALPH", "ICCP", "EXIF", "XMP ":
		default:
			return false
		}
		off += int(n) + int(n&1)
		if off > len(b) {
			return false
		}
	}
	return seen
}

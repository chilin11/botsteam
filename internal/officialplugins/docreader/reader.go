// Package docreader provides read-only, bounded OOXML text extraction.
package docreader

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

const maxSourceBytes int64 = 64 << 20

// Variables allow small, hermetic limit tests. They are not changed in production.
var (
	maxZipEntries          = 20000
	maxPartBytes     int64 = 64 << 20
	maxTotalBytes    int64 = 256 << 20
	maxTextRunes           = 5_000_000
	maxSharedStrings       = 2_000_000
	errTooLarge            = errors.New("document is too large to extract")
)

type arguments struct {
	Path     string  `json:"path"`
	Sheet    *string `json:"sheet"`
	Offset   *int    `json:"offset"`
	MaxChars *int    `json:"max_chars"`
}

type document struct {
	text  textBuf
	notes []string
	meta  map[string]any
}

// Tools returns the two protocol-v1 tool handlers.
func Tools() pluginkit.Tools {
	return pluginkit.Tools{
		"info": func(ctx pluginkit.Context, raw json.RawMessage) (any, error) { return handle(ctx, raw, true) },
		"read": func(ctx pluginkit.Context, raw json.RawMessage) (any, error) { return handle(ctx, raw, false) },
	}
}

func decode(raw json.RawMessage, info bool) (arguments, error) {
	var args arguments
	if err := pluginkit.DecodeArgs(raw, &args); err != nil {
		return args, errors.New("invalid arguments; check the tool's input schema")
	}
	// DecodeArgs accepts JSON null for scalar/pointer fields; the schemas do not.
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return args, errors.New("arguments must be an object")
	}
	for key, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return args, errors.New("arguments cannot be null")
		}
		if key != "path" && key != "sheet" && key != "offset" && key != "max_chars" {
			return args, errors.New("unknown argument; check the tool's input schema")
		}
		if info && key != "path" {
			return args, errors.New("info accepts only path")
		}
	}
	if strings.TrimSpace(args.Path) == "" || utf8.RuneCountInString(args.Path) > 4096 {
		return args, errors.New("path is required and must be at most 4096 characters")
	}
	// pluginkit cleans paths before checking them. Reject traversal components
	// explicitly, including a/../b, as promised by this plugin's schema.
	portable := strings.ReplaceAll(args.Path, "\\", "/")
	if strings.HasPrefix(portable, "/") || len(portable) > 1 && portable[1] == ':' {
		return args, errors.New("path must be workspace-relative")
	}
	for _, component := range strings.Split(portable, "/") {
		if component == ".." {
			return args, errors.New("path must not contain ..")
		}
	}
	if args.Offset != nil && *args.Offset < 0 {
		return args, errors.New("offset must be at least 0")
	}
	if args.MaxChars != nil && (*args.MaxChars < 1000 || *args.MaxChars > 100000) {
		return args, errors.New("max_chars must be between 1000 and 100000")
	}
	if args.Sheet != nil && (strings.TrimSpace(*args.Sheet) == "" || utf8.RuneCountInString(*args.Sheet) > 255) {
		return args, errors.New("sheet must contain between 1 and 255 characters")
	}
	return args, nil
}

func handle(ctx pluginkit.Context, raw json.RawMessage, info bool) (any, error) {
	args, err := decode(raw, info)
	if err != nil {
		return nil, err
	}
	format := strings.TrimPrefix(strings.ToLower(path.Ext(args.Path)), ".")
	switch format {
	case "doc", "xls", "ppt":
		return nil, errors.New("legacy binary Office format is not supported; convert to .docx/.xlsx/.pptx")
	case "pdf":
		return nil, errors.New("PDF is not supported by this plugin")
	case "docx", "xlsx", "pptx":
	default:
		return nil, errors.New("unsupported extension; use .docx, .xlsx or .pptx")
	}
	if format != "xlsx" && args.Sheet != nil {
		return nil, errors.New("sheet is valid only for .xlsx files")
	}
	root, err := pluginkit.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, size, err := pluginkit.Open(root, args.Path, maxSourceBytes)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var magic [4]byte
	file.ReadAt(magic[:], 0)
	if magic == [4]byte{0xd0, 0xcf, 0x11, 0xe0} {
		return nil, errors.New("password-protected or legacy file is not supported")
	}
	a, err := openArchive(file, size, format)
	if err != nil {
		return nil, err
	}
	var doc document
	switch format {
	case "docx":
		doc, err = readWord(a)
	case "xlsx":
		doc, err = readExcel(a, args.Sheet, info)
	case "pptx":
		doc, err = readPowerPoint(a, info)
	}
	if err != nil {
		return nil, err
	}
	if doc.meta == nil {
		doc.meta = map[string]any{}
	}
	if doc.notes == nil {
		doc.notes = []string{}
	}
	if doc.text.capped {
		doc.notes = append(doc.notes, "Extracted text was capped at 5,000,000 characters; later content is omitted.")
		doc.meta["total_chars_capped"] = true
	}
	out := map[string]any{"path": args.Path, "format": format}
	if info {
		out["size_bytes"] = size
		for key, value := range doc.meta {
			out[key] = value
		}
		if len(doc.notes) > 0 {
			out["notes"] = doc.notes
		}
		return fitReply(out, false)
	}
	for _, key := range []string{"sheet", "sheets", "slides", "total_chars_capped"} {
		if value, ok := doc.meta[key]; ok {
			out[key] = value
		}
	}
	offset, limit := 0, 20000
	if args.Offset != nil {
		offset = *args.Offset
	}
	if args.MaxChars != nil {
		limit = *args.MaxChars
	}
	text := doc.text.b.String()
	start := runeIndex(text, offset)
	rest := text[start:]
	returned := min(limit, utf8.RuneCountInString(rest))
	out["text"] = rest[:runeIndex(rest, returned)]
	out["offset"], out["returned_chars"], out["total_chars"] = offset, returned, doc.text.runes
	out["truncated"] = offset < doc.text.runes && returned < doc.text.runes-offset
	out["next_offset"] = nil
	if out["truncated"] == true {
		out["next_offset"] = offset + returned
	}
	out["notes"] = doc.notes
	return fitReply(out, true)
}

// Very large sheet/title metadata must not cause pluginkit to drop an otherwise
// usable text window. Return a short error for info; for read, shorten the window
// when JSON escaping makes it exceed the protocol budget.
func fitReply(out map[string]any, window bool) (any, error) {
	for {
		raw, err := pluginkit.Marshal(out)
		if err != nil {
			return nil, errors.New("cannot encode result")
		}
		if len(raw) <= pluginkit.MaxResultBytes {
			return out, nil
		}
		n, _ := out["returned_chars"].(int)
		if !window || n <= 1 {
			return nil, errors.New("document overview is too large to return")
		}
		n /= 2
		out["text"] = out["text"].(string)[:runeIndex(out["text"].(string), n)]
		out["returned_chars"], out["truncated"] = n, true
		out["next_offset"] = out["offset"].(int) + n
	}
}

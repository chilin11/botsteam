// Package sampleplugin provides dependency-free example tools shared by the
// BotsTeam native protocol and standard MCP stdio. No files/network are accessed.
package sampleplugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const MaxTextBytes = 64 * 1024
const MaxMessageBytes = 256 * 1024

func decode(raw []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return errors.New("invalid arguments; check the tool input schema")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("one JSON object is required")
	}
	return nil
}

// Execute processes literal text only. Errors never echo the supplied text.
func Execute(tool string, raw json.RawMessage) (any, error) {
	if len(raw) > 128*1024 || !utf8.Valid(raw) {
		return nil, errors.New("arguments must be valid UTF-8 JSON <=128 KiB")
	}
	var args struct {
		Text   *string `json:"text"`
		Indent *int    `json:"indent,omitempty"`
	}
	if err := decode(raw, &args); err != nil {
		return nil, err
	}
	if args.Text == nil || len(*args.Text) > MaxTextBytes {
		return nil, errors.New("text is required and must be <=64 KiB UTF-8")
	}
	text := *args.Text
	switch tool {
	case "text_stats":
		if args.Indent != nil {
			return nil, errors.New("text_stats accepts only text")
		}
		lines := 0
		if text != "" {
			lines = strings.Count(text, "\n")
			if !strings.HasSuffix(text, "\n") {
				lines++
			}
		}
		return struct {
			Bytes      int `json:"bytes"`
			Characters int `json:"characters"`
			Words      int `json:"words"`
			Lines      int `json:"lines"`
		}{len(text), utf8.RuneCountInString(text), len(strings.Fields(text)), lines}, nil
	case "json_format":
		indent := 2
		if args.Indent != nil {
			indent = *args.Indent
		}
		if indent < 0 || indent > 8 {
			return nil, errors.New("indent must be an integer from 0 to 8")
		}
		if !json.Valid([]byte(text)) {
			return nil, errors.New("text is not valid JSON; comments and trailing commas are not supported")
		}
		var formatted bytes.Buffer
		var err error
		if indent == 0 {
			err = json.Compact(&formatted, []byte(text))
		} else {
			err = json.Indent(&formatted, []byte(text), "", strings.Repeat(" ", indent))
		}
		if err != nil || formatted.Len() > 512*1024 {
			return nil, errors.New("formatted JSON exceeds the 512 KiB output limit")
		}
		return struct {
			Valid bool   `json:"valid"`
			Text  string `json:"text"`
		}{true, formatted.String()}, nil
	default:
		return nil, errors.New("unknown tool")
	}
}

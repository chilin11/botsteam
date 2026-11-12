// Package devkit implements bounded local developer utilities. Handlers never
// access files, the network, the shell, or the supplied workspace.
package devkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

const maxTextBytes = 64 << 10

// Tools returns the plugin's tool table, keyed by manifest tool name.
func Tools() pluginkit.Tools {
	return pluginkit.Tools{
		"calc": calcTool, "time": timeTool, "hash": hashTool,
		"encode": encodeTool, "uuid": uuidTool, "regex": regexTool,
	}
}

// Reject null fields and case-insensitive field aliases accepted by encoding/json;
// also bound DecodeArgs' unknown-field message without echoing supplied values.
func decodeArgs(raw json.RawMessage, value any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 128<<10 || raw[0] != '{' {
		return errors.New("arguments must be a JSON object")
	}
	if err := pluginkit.DecodeArgs(raw, value); err != nil {
		if len(err.Error()) > 160 {
			return errors.New("invalid or unknown argument; check the input schema")
		}
		return err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return errors.New("arguments must be a JSON object")
	}
	typ := reflect.TypeOf(value).Elem()
	allowed := make(map[string]bool, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		allowed[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	for key, v := range fields {
		if !allowed[key] {
			return errors.New("unknown argument; use the exact names from the input schema")
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errors.New("arguments cannot be null; omit optional arguments instead")
		}
	}
	return nil
}

func intArg(name string, value *int, def, lo, hi int) (int, error) {
	if value == nil {
		return def, nil
	}
	if *value < lo || *value > hi {
		return 0, fmt.Errorf("%s must be between %d and %d", name, lo, hi)
	}
	return *value, nil
}

func textArg(name string, value *string) (string, error) {
	if value == nil {
		return "", fmt.Errorf("%s is required", name)
	}
	if len(*value) > maxTextBytes {
		return "", fmt.Errorf("%s exceeds 64 KiB", name)
	}
	if !utf8.ValidString(*value) {
		return "", fmt.Errorf("%s must be UTF-8", name)
	}
	return *value, nil
}

func enumArg(name, value string, allowed ...string) error {
	for _, option := range allowed {
		if value == option {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of: %s", name, strings.Join(allowed, ", "))
}

func clipRunes(text string, limit int) (string, bool) {
	count := 0
	for index := range text {
		if count == limit {
			return text[:index], true
		}
		count++
	}
	return text, false
}

func clipBytes(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit], true
}

func formatInstant(t time.Time) string { return t.Format(time.RFC3339Nano) }

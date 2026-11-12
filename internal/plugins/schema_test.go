package plugins

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/permissions"
)

const toolSchema = `{
  "type": "object",
  "properties": {
    "path": {"type": "string", "minLength": 1, "maxLength": 20, "description": "relative path"},
    "mode": {"type": "string", "enum": ["fast", "full"], "default": "fast"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
    "ratio": {"type": "number", "minimum": 0, "maximum": 1},
    "version": {"type": "integer", "enum": [4, 7]},
    "deep": {"type": "boolean"},
    "tags": {"type": "array", "items": {"type": "string", "maxLength": 5}, "minItems": 1, "maxItems": 3},
    "filter": {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"], "additionalProperties": false}
  },
  "required": ["path"],
  "additionalProperties": false
}`

func TestSchemaRejectsUnenforceableDefinitions(t *testing.T) {
	if _, err := parseSchema(json.RawMessage(toolSchema)); err != nil {
		t.Fatalf("valid schema rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"unsupported keyword":        `{"type":"object","properties":{"a":{"type":"string","pattern":"^a"}},"additionalProperties":false}`,
		"composition":                `{"type":"object","oneOf":[],"additionalProperties":false}`,
		"root not object":            `{"type":"string"}`,
		"null":                       `null`,
		"open object":                `{"type":"object","properties":{}}`,
		"additional true":            `{"type":"object","additionalProperties":true}`,
		"open nested object":         `{"type":"object","properties":{"a":{"type":"object"}},"additionalProperties":false}`,
		"undeclared required":        `{"type":"object","properties":{},"required":["a"],"additionalProperties":false}`,
		"repeated required":          `{"type":"object","properties":{"a":{"type":"string"}},"required":["a","a"],"additionalProperties":false}`,
		"unknown type":               `{"type":"object","properties":{"a":{"type":"date"}},"additionalProperties":false}`,
		"string bound on integer":    `{"type":"object","properties":{"a":{"type":"integer","maxLength":3}},"additionalProperties":false}`,
		"numeric bound on string":    `{"type":"object","properties":{"a":{"type":"string","minimum":1}},"additionalProperties":false}`,
		"enum on boolean":            `{"type":"object","properties":{"a":{"type":"boolean","enum":[true]}},"additionalProperties":false}`,
		"mixed enum":                 `{"type":"object","properties":{"a":{"type":"string","enum":["x",1]}},"additionalProperties":false}`,
		"empty enum":                 `{"type":"object","properties":{"a":{"type":"string","enum":[]}},"additionalProperties":false}`,
		"null string enum":           `{"type":"object","properties":{"a":{"type":"string","enum":[null]}},"additionalProperties":false}`,
		"null number enum":           `{"type":"object","properties":{"a":{"type":"number","enum":[null]}},"additionalProperties":false}`,
		"noninteger enum":            `{"type":"object","properties":{"a":{"type":"integer","enum":[1.5]}},"additionalProperties":false}`,
		"array without items":        `{"type":"object","properties":{"a":{"type":"array"}},"additionalProperties":false}`,
		"inverted bounds":            `{"type":"object","properties":{"a":{"type":"integer","minimum":5,"maximum":1}},"additionalProperties":false}`,
		"negative length":            `{"type":"object","properties":{"a":{"type":"string","minLength":-1}},"additionalProperties":false}`,
		"default violates schema":    `{"type":"object","properties":{"a":{"type":"integer","maximum":3,"default":9}},"additionalProperties":false}`,
		"default of wrong type":      `{"type":"object","properties":{"a":{"type":"string","default":1}},"additionalProperties":false}`,
		"too deep":                   `{"type":"object","properties":{"a":{"type":"object","properties":{"b":{"type":"object","properties":{"c":{"type":"object","properties":{"d":{"type":"string"}},"additionalProperties":false}},"additionalProperties":false}},"additionalProperties":false}},"additionalProperties":false}`,
		"trailing data":              `{"type":"object","additionalProperties":false} {}`,
		"oversized":                  `{"type":"object","description":"` + strings.Repeat("x", maxSchemaBytes) + `","additionalProperties":false}`,
		"properties on scalar":       `{"type":"object","properties":{"a":{"type":"string","properties":{}}},"additionalProperties":false}`,
		"items on scalar":            `{"type":"object","properties":{"a":{"type":"string","items":{"type":"string"}}},"additionalProperties":false}`,
		"null property":              `{"type":"object","properties":{"a":null},"additionalProperties":false}`,
		"wrong keyword type":         `{"type":"object","properties":{"a":{"type":"string","maxLength":"3"}},"additionalProperties":false}`,
		"additional on scalar false": `{"type":"object","properties":{"a":{"type":"string","additionalProperties":false}},"additionalProperties":false}`,
	} {
		if _, err := parseSchema(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSchemaValidatesArgumentsWithoutEchoingValues(t *testing.T) {
	s, err := parseSchema(json.RawMessage(toolSchema))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{
		`{"path":"a.txt"}`,
		`{"path":"报告.docx","mode":"full","limit":100,"ratio":0.5,"version":7,"deep":true,"tags":["a","b"],"filter":{"name":"x"}}`,
		`{"path":"a","limit":1,"ratio":1,"version":4}`,
	} {
		if err := s.validateArgs(json.RawMessage(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	const secret = "hunter2-secret"
	for args, want := range map[string]string{
		`{}`:                                    `input is missing required argument "path"`,
		`{"path":"a","extra":"` + secret + `"}`: `input has unknown argument "extra"`,
		`{"path":7}`:                            `input.path must be a string`,
		`{"path":""}`:                           `input.path has 0 characters, outside the allowed length`,
		`{"path":"` + strings.Repeat("长", 21) + `"}`:  `input.path has 21 characters, outside the allowed length`,
		`{"path":"a","mode":"` + secret + `"}`:        `input.mode is not one of the allowed values`,
		`{"path":"a","limit":0}`:                      `input.limit is outside the allowed range`,
		`{"path":"a","limit":1.5}`:                    `input.limit must be an integer`,
		`{"path":"a","limit":"5"}`:                    `input.limit must be a number`,
		`{"path":"a","ratio":1.01}`:                   `input.ratio is outside the allowed range`,
		`{"path":"a","version":5}`:                    `input.version is not one of the allowed values`,
		`{"path":"a","deep":"yes"}`:                   `input.deep must be true or false`,
		`{"path":"a","tags":[]}`:                      `input.tags has 0 items, outside the allowed count`,
		`{"path":"a","tags":["a","b","c","d"]}`:       `input.tags has 4 items, outside the allowed count`,
		`{"path":"a","tags":["ok","` + secret + `"]}`: `input.tags[1] has 14 characters, outside the allowed length`,
		`{"path":"a","tags":"a"}`:                     `input.tags must be an array`,
		`{"path":"a","filter":{}}`:                    `input.filter is missing required argument "name"`,
		`{"path":"a","filter":{"name":"x","y":1}}`:    `input.filter has unknown argument "y"`,
		`{"path":null}`:                               `input.path must be a string`,
		`["a"]`:                                       `input must be an object`,
		`{"path":"a"} {}`:                             `arguments must be one JSON object`,
	} {
		err := s.validateArgs(json.RawMessage(args))
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", args, err, want)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("error echoes a supplied value: %v", err)
		}
	}
}

func writeTestPackage(t *testing.T, root, id, version, body string, tools ...Tool) {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if len(tools) == 0 {
		tools = []Tool{{Name: "run", Description: "Fixture only; never executed"}}
	}
	raw, err := json.Marshal(Manifest{Protocol: ProtocolVersion, ID: id, Name: "Fixture " + id, Version: version, Description: "Fixture package " + id, Command: testCommand(), Capabilities: []string{}, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Discovery checks executability only; these fixtures are never run.
	if err := os.WriteFile(filepath.Join(dir, testCommand()), []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func testCommand() string {
	if runtime.GOOS == "windows" {
		return "run.exe"
	}
	return "run"
}

func TestManifestSchemaIsCheckedAtDiscoveryAndBeforeConsent(t *testing.T) {
	root := t.TempDir()
	writeTestPackage(t, root, "good", "1.0.0", "bin", Tool{Name: "read", Description: "Read", InputSchema: json.RawMessage(toolSchema)}, Tool{Name: "free", Description: "No schema"})
	writeTestPackage(t, root, "bad", "1.0.0", "bin", Tool{Name: "read", Description: "Read", InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"string","format":"uri"}},"additionalProperties":false}`)})
	m, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bad := m.plugins["bad"]; !strings.Contains(bad.Error, "tool read: input_schema") || m.Enable("bad", true) == nil {
		t.Fatalf("invalid schema must make the package invalid: %+v", bad)
	}
	if err := m.Enable("good", true); err != nil {
		t.Fatal(err)
	}
	run := permissions.Run{RunID: "r", TaskID: "t", ProjectID: "p", Root: root}
	// Malformed arguments stop before any consent prompt or process start.
	_, err = m.Call(t.Context(), run, "c1", "good", "read", json.RawMessage(`{"path":"a","limit":1000}`))
	if err == nil || !strings.Contains(err.Error(), "invalid plugin arguments: input.limit is outside the allowed range") {
		t.Fatalf("schema violation: %v", err)
	}
	// Valid arguments reach the permission gate (no broker here: denied).
	if _, err = m.Call(t.Context(), run, "c2", "good", "read", json.RawMessage(`{"path":"a"}`)); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("valid call should reach the permission gate: %v", err)
	}
	// A tool without input_schema keeps the protocol-v1 behaviour.
	if _, err = m.Call(t.Context(), run, "c3", "good", "free", json.RawMessage(`{"anything":[1,2]}`)); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("schema-less tool should reach the permission gate: %v", err)
	}
}

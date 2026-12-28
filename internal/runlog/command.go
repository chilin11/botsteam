package runlog

import (
	"encoding/json"
	"fmt"
	"iter"
	"path"
	"regexp"
	"sort"
	"strings"
)

// NewCommandCapture keeps only the command family. As with NewCapture, pass
// Finish's result to Run.Save to retain the complete sanitized log.
func NewCommandCapture(command string, emit func(string, int, bool)) *Capture {
	c := NewCapture(emit)
	c.kind = commandKind(command)
	return c
}

var simpleCommand = regexp.MustCompile(`^[a-zA-Z0-9_./:=,@+% \t-]+$`)

func commandKind(command string) string {
	if !simpleCommand.MatchString(command) {
		return ""
	}
	args := strings.Fields(command)
	if len(args) == 0 {
		return ""
	}
	if strings.HasPrefix(args[0], "TMPDIR=/") && len(args) > 1 {
		args = args[1:]
	}
	if strings.Contains(args[0], "=") || strings.HasSuffix(args[0], "/") {
		return ""
	}
	bin := path.Base(args[0])
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch bin {
	case "go":
		if sub == "test" || sub == "build" {
			return "go_" + sub
		}
	case "git":
		if sub == "status" || sub == "diff" {
			return "git_" + sub
		}
	case "gradle", "gradlew":
		return "gradle"
	case "rg":
		return "rg"
	case "jest", "vitest":
		return "npm_test"
	case "node":
		if sub == "--test" {
			return "npm_test"
		}
	case "npx", "npm", "pnpm", "yarn":
		if sub == "test" || sub == "t" || sub == "jest" || sub == "vitest" || sub == "run" && len(args) > 2 && args[2] == "test" {
			return "npm_test"
		}
	case "cat", "jq", "curl":
		return "json"
	}
	for _, arg := range args[1:] {
		if arg == "--json" || arg == "-json" {
			return "json"
		}
	}
	return ""
}

// Parse only the sanitized, bounded copy after the pipes drain. A failed
// recognizer leaves the streaming generic summary untouched.
func commandSummary(kind string, data []byte) string {
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return ""
	}
	lines := strings.SplitSeq(text, "\n")
	switch kind {
	case "go_test", "go_build", "gradle", "npm_test":
		return diagnostics(kind, lines)
	case "git_status", "rg":
		return groupedFiles(kind, lines)
	case "git_diff":
		return diffSummary(lines)
	case "json":
		return jsonSummary(lines)
	}
	return ""
}

// Reserve wire space for the report envelope, log reference and counters.
type excerpts struct {
	strings.Builder
	remaining int
	omitted   bool
}

func (b *excerpts) add(line string) {
	if b.remaining <= 0 {
		b.omitted = true
		return
	}
	s := clip(line, 1536, false) + "\n"
	raw, _ := json.Marshal(s)
	if len(raw)-2 > b.remaining {
		b.omitted = true
		return
	}
	b.remaining -= len(raw) - 2
	b.WriteString(s)
}
func (b *excerpts) render() string {
	if b.omitted {
		return b.String() + "… more in full output …\n"
	}
	return b.String()
}

var visibleJSONFields = regexp.MustCompile(`^(?:id|name|type|status|message|error|errors|code|data|items|results|count|total|path|version|value|size|ok|success|title|description|time|timestamp|files|line|children|tags|users|entries|packages|dependencies)$`)

func jsonSummary(lines iter.Seq[string]) string {
	var docs, objects, arrays, items int
	fields := map[string]bool{}
	collect := func(obj map[string]any) {
		for key := range obj {
			if visibleJSONFields.MatchString(key) {
				fields[key] = true
			}
		}
	}
	collectArray := func(a []any) {
		arrays++
		items += len(a)
		for _, item := range a {
			if obj, ok := item.(map[string]any); ok {
				collect(obj)
			}
		}
	}
	for line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var doc any
		if json.Unmarshal([]byte(line), &doc) != nil {
			return ""
		}
		docs++
		switch v := doc.(type) {
		case []any:
			collectArray(v)
		case map[string]any:
			objects++
			collect(v)
			for key, child := range v {
				if a, ok := child.([]any); ok && visibleJSONFields.MatchString(key) {
					collectArray(a)
				}
			}
		default:
			return ""
		}
	}
	if docs == 0 {
		return ""
	}
	var names []string
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return fmt.Sprintf("JSON documents=%d objects=%d arrays=%d items=%d fields=[%s]\n", docs, objects, arrays, items, strings.Join(names, ", "))
}

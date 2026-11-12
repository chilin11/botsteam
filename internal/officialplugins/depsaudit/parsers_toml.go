package depsaudit

import "strings"

// Minimal TOML package blocks, not a general TOML evaluator. We never resolve
// variables, run scripts, or fetch registry metadata while parsing.
func tomlString(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 2 {
		return ""
	}
	switch value[0] {
	case '"':
		var text strings.Builder
		for i := 1; i < len(value); i++ {
			switch value[i] {
			case '\\':
				i++
				if i < len(value) {
					text.WriteByte(value[i])
				}
			case '"':
				return text.String()
			default:
				text.WriteByte(value[i])
			}
		}
	case '\'':
		if end := strings.IndexByte(value[1:], '\''); end >= 0 {
			return value[1 : end+1]
		}
	}
	return ""
}
func tomlPackages(data []byte) []map[string]string {
	var blocks []map[string]string
	var current map[string]string
	state := ""
	for line := range lines(data) {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			header := strings.TrimSpace(line)
			switch {
			case header == "[[package]]":
				if len(blocks) > maxPkgsPerFile+1 {
					return blocks
				}
				current = map[string]string{}
				blocks = append(blocks, current)
				state = "package"
			case current != nil && header == "[package.source]":
				state = "source"
			case current != nil && (strings.HasPrefix(header, "[package.") || strings.HasPrefix(header, "[[package.")):
				state = "other"
			default:
				current = nil
				state = ""
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || current == nil {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch state {
		case "package":
			switch key {
			case "name", "version", "source", "category":
				current[key] = value
			}
		case "source":
			if key == "type" {
				current["source.type"] = tomlString(value)
			}
		}
	}
	return blocks
}
func parsePoetryLock(data []byte) (parsed, error) {
	var out parsed
	for _, block := range tomlPackages(data) {
		switch block["source.type"] {
		case "", "legacy":
		case "directory", "file":
			continue
		default:
			out.skipped++
			continue
		}
		var dev *bool
		switch tomlString(block["category"]) {
		case "dev":
			dev = &boolTrue
		case "main":
			dev = &boolFalse
		}
		out.add(ecoPyPI, tomlString(block["name"]), tomlString(block["version"]), dev)
	}
	return out, nil
}
func parseUvLock(data []byte) (parsed, error) {
	var out parsed
	for _, block := range tomlPackages(data) {
		source := block["source"]
		switch {
		case source == "" || strings.Contains(source, "registry"):
		case strings.Contains(source, "virtual") || strings.Contains(source, "editable") || strings.Contains(source, "directory") || strings.Contains(source, "path"):
			continue
		default:
			out.skipped++
			continue
		}
		out.add(ecoPyPI, tomlString(block["name"]), tomlString(block["version"]), nil)
	}
	return out, nil
}
func parseCargoLock(data []byte) (parsed, error) {
	var out parsed
	for _, block := range tomlPackages(data) {
		source := tomlString(block["source"])
		switch {
		case source == "":
			continue
		case strings.HasPrefix(source, "registry+") || strings.HasPrefix(source, "sparse+"):
			out.add(ecoCrates, tomlString(block["name"]), tomlString(block["version"]), nil)
		default:
			out.skipped++
		}
	}
	return out, nil
}

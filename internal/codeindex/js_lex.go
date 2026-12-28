package codeindex

import "strings"

// Keep offsets and line numbers stable; symbol bodies still come from the original text.
func jsCodeLines(text string) []string {
	buf := []byte(text)
	var quote byte
	var escaped, inClass bool
	canRegex := true
	for i := 0; i < len(buf); i++ {
		c := buf[i]
		if c == '\n' {
			if quote == 'L' || quote == '/' || (!escaped && (quote == '\'' || quote == '"')) {
				quote = 0
			}
			escaped = false
			continue
		}
		if quote != 0 {
			buf[i] = ' '
			switch {
			case quote == 'L':
			case quote == 'B':
				if c == '*' && i+1 < len(buf) && buf[i+1] == '/' {
					i++
					buf[i] = ' '
					quote = 0
				}
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case quote == '/' && c == '[':
				inClass = true
			case quote == '/' && c == ']':
				inClass = false
			case c == quote && !inClass:
				quote = 0
				canRegex = false
			}
			continue
		}
		if c == '/' && i+1 < len(buf) && (buf[i+1] == '/' || buf[i+1] == '*') {
			quote = 'L'
			if buf[i+1] == '*' {
				quote = 'B'
			}
			buf[i], buf[i+1] = ' ', ' '
			i++
			continue
		}
		if c == '\'' || c == '"' || c == '`' || c == '/' && canRegex {
			quote, inClass, buf[i] = c, false, ' '
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			continue
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' {
			start := i
			for i+1 < len(buf) && jsIdentByte(buf[i+1]) {
				i++
			}
			switch text[start : i+1] {
			case "return", "case", "throw", "yield", "typeof", "delete", "void":
				canRegex = true
			default:
				canRegex = false
			}
			continue
		}
		canRegex = strings.IndexByte("(=:[,!&|?;{}>+-*%~^", c) >= 0
	}
	return strings.Split(string(buf), "\n")
}

func jsIdentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$' || c >= '0' && c <= '9'
}

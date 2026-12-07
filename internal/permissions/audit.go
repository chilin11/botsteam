package permissions

import (
	"encoding/json"
	"regexp"
	"strings"
)

const hiddenAuditValue = "[redacted]"

var (
	// Also matches PEM with literal backslash-n line endings, and fails closed on an unterminated block.
	privateBlock     = regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)
	cookieLine       = regexp.MustCompile(`(?im)(\b(?:set[-_]?cookie|cookie)["']?[\t ]*[:=][\t ]*)[^\r\n]*`)
	auditAssignments = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(\b(?:Bearer|Basic)[\t ]+)[\w.+/=-]+`),
		regexp.MustCompile(`(?i)(\b(?:api[_-]?key|access[_-]?token|password|secret|authorization|credentials?|private[_-]?key)["']?\s*[=:]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s;&]+)`),
		regexp.MustCompile(`(?i)((?:--api-key|--token|--password|--secret|--credentials?|--private-key)\s+)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s;&]+)`),
	}
	auditToken = regexp.MustCompile(`(?i)\bsk-[a-z\d_-]{12,}`)
)

func secretAuditKey(key string) bool {
	key = strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
	switch key {
	case "apikey", "accesstoken", "password", "secret", "authorization", "cookie", "setcookie", "credential", "credentials", "privatekey":
		return true
	}
	return false
}

func redactAuditValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if secretAuditKey(key) {
				v[key] = hiddenAuditValue
			} else {
				v[key] = redactAuditValue(item)
			}
		}
	case []any:
		for i := range v {
			v[i] = redactAuditValue(v[i])
		}
	case string:
		return RedactAuditText(v)
	}
	return value
}

func redactAuditLine(text string) string {
	text = privateBlock.ReplaceAllString(text, hiddenAuditValue)
	text = cookieLine.ReplaceAllString(text, `${1}`+hiddenAuditValue)
	for _, pattern := range auditAssignments {
		text = pattern.ReplaceAllString(text, `${1}`+hiddenAuditValue)
	}
	return auditToken.ReplaceAllString(text, hiddenAuditValue)
}

// RedactAuditText runs on the original value, before any display or storage cap.
// JSON-formatted tool output can carry sensitive values under structured keys.
func RedactAuditText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed != "" && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var value any
		if dec.Decode(&value) == nil {
			if encoded, err := json.Marshal(redactAuditValue(value)); err == nil {
				return string(encoded)
			}
		}
	}
	return redactAuditLine(text)
}

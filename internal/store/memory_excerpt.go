package store

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

// MemoryInputError exposes only fixed diagnostics, never the rejected text.
type MemoryInputError struct {
	Reason  string `json:"reason"`
	Field   string `json:"field"`
	Message string `json:"error"`
}

func (e *MemoryInputError) Error() string             { return e.Message }
func (e *MemoryInputError) Unwrap() error             { return ErrMemoryInput }
func (e *MemoryInputError) MemoryInputReason() string { return e.Reason }

func credentialInputError(field string) error {
	return &MemoryInputError{"possible_credential", field, "possible credential detected; remove secrets before saving memory"}
}

func normalizeWriteAliases(values []string) ([]string, error) {
	aliases, err := normalizeMemoryAliases(values)
	if err != nil && len(values) <= 8 {
		for _, v := range values {
			if memorySecret.MatchString(strings.TrimSpace(v)) {
				return nil, credentialInputError("aliases")
			}
		}
	}
	return aliases, err
}

func safeSummary(s string) bool {
	if s == "" {
		return true
	}
	return validateSummary(&core.MemoryEntry{Summary: s}) == nil
}
func validateSummary(m *core.MemoryEntry) error {
	raw := m.Summary
	if raw == "" {
		return nil
	}
	invalid := &MemoryInputError{"summary_invalid", "summary", "summary must be one sentence on a single line"}
	if !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsAny(raw, "\u2028\u2029") {
		return invalid
	}
	m.Summary = strings.TrimSpace(raw)
	if memorySecret.MatchString(m.Summary) {
		return credentialInputError("summary")
	}
	if utf8.RuneCountInString(m.Summary) > core.MemorySummaryMaxRunes {
		return &MemoryInputError{"summary_too_long", "summary", "summary exceeds 120 characters"}
	}
	r := []rune(m.Summary)
	if firstSentenceEnd(r) < len(r) {
		return invalid
	}
	return nil
}

func sentenceBreak(r []rune, i int) bool {
	if r[i] == '.' {
		return i+1 == len(r) || unicode.IsSpace(r[i+1]) || strings.ContainsRune(`”’"')】`, r[i+1])
	}
	return strings.ContainsRune("。！？!?；;\r\n\u2028\u2029", r[i])
}
func firstSentenceEnd(r []rune) int {
	for i := range r {
		if !sentenceBreak(r, i) {
			continue
		}
		if unicode.IsSpace(r[i]) {
			return i
		}
		return sentenceTail(r, i+1)
	}
	return len(r)
}

func sentenceTail(r []rune, i int) int {
	for i < len(r) && strings.ContainsRune(`!?！？。”’"')】`, r[i]) {
		i++
	}
	return i
}

// EffectiveMemorySummary is display-only. Never derive text from a blocked row.
func EffectiveMemorySummary(m core.MemoryEntry) (text, source string) {
	if !runtimeMemoryTextSafe(&m) {
		return "", ""
	}
	if text = strings.TrimSpace(m.Summary); text != "" {
		return text, "authored"
	}
	r := []rune(strings.TrimSpace(m.Content))
	if len(r) == 0 {
		return "", ""
	}
	r = r[:firstSentenceEnd(r)]
	if len(r) > core.MemorySummaryMaxRunes {
		return string(r[:core.MemorySummaryMaxRunes-1]) + "…", "content_excerpt"
	}
	return strings.TrimSpace(string(r)), "content_excerpt"
}

// MemorySnippet uses the admitted query, not the sorted, capped matched_terms.
func MemorySnippet(m core.MemoryEntry, query string) string {
	if m.Retrieval == nil || m.Retrieval.Method != "keyword" || !slices.Contains(m.Retrieval.Fields, "content") || !runtimeMemoryTextSafe(&m) {
		return ""
	}
	start, end := memoryBodyHit(strings.ToLower(m.Content), strings.ToLower(strings.TrimSpace(query)))
	if start < 0 || end-start > 158 {
		return ""
	}
	r := []rune(m.Content)
	left := max(0, start-min(40, 158-(end-start)))
	right := min(len(r), end+80, left+158)
	cutLeft, cutRight := left > 0, right < len(r)
	for i := start - 1; i >= max(left-1, 0); i-- {
		if sentenceBreak(r, i) {
			left = i + 1
			cutLeft = false
			break
		}
	}
	for i := end - 1; i < right; i++ {
		if sentenceBreak(r, i) {
			right = sentenceTail(r[:right], i+1)
			cutRight = false
			break
		}
	}
	text := strings.TrimSpace(string(r[left:right]))
	if cutLeft {
		text = "…" + text
	}
	if cutRight {
		text += "…"
	}
	if summary, _ := EffectiveMemorySummary(m); text == summary {
		return ""
	}
	return text
}

// Convert positions in the lowercased text to rune offsets before slicing the
// original: Unicode case conversion can change the byte length of a letter.
func memoryBodyHit(body, q string) (int, int) {
	if q == "" {
		return -1, -1
	}
	if i := memoryLiteralIndex(body, q, true); i >= 0 {
		start := utf8.RuneCountInString(body[:i])
		return start, start + utf8.RuneCountInString(q)
	}
	best, size := -1, 0
	consider := func(i, n int) {
		if i >= 0 && (best < 0 || i < best || i == best && n > size) {
			best, size = i, n
		}
	}
	for token, han := range memoryQueryTokens(q) {
		if han || strings.Contains(token, "_") {
			consider(strings.Index(body, token), len(token))
			continue
		}
		technical := strings.ContainsAny(token, "+#")
		offset := 0
		for _, word := range strings.FieldsFunc(body, func(r rune) bool {
			return unicode.Is(unicode.Han, r) || !unicode.IsLetter(r) && !unicode.IsDigit(r) && !(technical && strings.ContainsRune("+#_", r))
		}) {
			i := offset + strings.Index(body[offset:], word)
			offset = i + len(word)
			if memoryTokenMatch(word, token, false) {
				consider(i, len(word))
				break
			}
		}
	}
	if best < 0 {
		return -1, -1
	}
	return utf8.RuneCountInString(body[:best]), utf8.RuneCountInString(body[:best+size])
}

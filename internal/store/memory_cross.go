package store

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

// Only for the optional cross-environment lane. Split before forming Han
// bigrams so the joins between two generic words are not independent evidence.
var crossFiller = func() *strings.Replacer {
	var pairs []string
	for _, word := range strings.Fields("不能 不要 引入 项目 可以 需要 这个 避免 尽量 问题 修改 进行 继续 注意 其他 一下 优化 很好 新的 都可以") {
		pairs = append(pairs, word, " ")
	}
	return strings.NewReplacer(pairs...)
}()

// CrossMemoryEvidence returns nil for generic requests. The public retrieval
// explanation is truncated; re-evaluate evidence on the original fields.
func CrossMemoryEvidence(query string) func(core.MemoryEntry) bool {
	cleaned := crossFiller.Replace(query)
	tokens := memoryQueryTokens(cleaned)
	for word, han := range tokens {
		if han && utf8.RuneCountInString(word) < 2 {
			delete(tokens, word)
		}
	}
	if len(tokens) < 3 {
		return nil
	}
	concepts := memoryQueryConcepts(cleaned, tokens)
	phrases := strings.FieldsFunc(strings.ToLower(cleaned), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' })
	return func(m core.MemoryEntry) bool {
		if m.Retrieval == nil || m.Retrieval.Method != "keyword" {
			return false
		}
		anchor := strings.ToLower(m.Title + "\n" + strings.Join(m.Aliases, "\n"))
		body := strings.ToLower(m.Content)
		hits := map[string]bool{}
		anchored := 0
		for word, han := range tokens {
			if memoryTokenMatch(anchor, word, han) {
				anchored++
				hits[word] = true
			} else if memoryTokenMatch(body, word, han) {
				hits[word] = true
			}
		}
		if len(hits) < 3 || anchored < 2 {
			return false
		}
		if count, _ := conceptEvidence(concepts, hits); count >= 2 {
			return true
		}
		for _, phrase := range phrases {
			if utf8.RuneCountInString(phrase) >= 4 && strings.Contains(anchor, phrase) && (strings.Contains(phrase, "_") || strings.IndexFunc(phrase, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0) {
				return true
			}
		}
		return false
	}
}

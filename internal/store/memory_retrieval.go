package store

import (
	"errors"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

// MaxMemoryQueryBytes bounds internal recall; manual tools keep their smaller budgets.
const MaxMemoryQueryBytes = 16 * 1024

// Aliases are authored search hints, not inferred facts or a semantic index.
func normalizeMemoryAliases(values []string) ([]string, error) {
	if len(values) > 8 {
		return nil, errors.New("memory allows at most 8 aliases")
	}
	out := []string{}
	seen := map[string]bool{}
	size := 0
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		size += len(value)
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) > 48 || size > 512 || strings.IndexFunc(value, unicode.IsControl) >= 0 || memorySecret.MatchString(value) {
			return nil, errors.New("memory aliases require short non-secret text (48 characters each, 512 bytes total)")
		}
		key := strings.ToLower(value)
		if !seen[key] {
			seen[key] = true
			out = append(out, value)
		}
	}
	return out, nil
}

var memoryStopWords = func() map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields("a an and are as at be been but by can could did do does for from had has have how i if in into is it its me my of on or our please should that the their them there these they this to us was we were what when where which who why will with would you your about tell use using used") {
		out[word] = true
	}
	return out
}()
var memoryQuestionWords = strings.NewReplacer("请问", " ", "告诉我", " ", "帮我", " ", "一下", " ", "怎么", " ", "如何", " ", "什么", " ", "是否", " ", "那个", " ", "这个", " ", "总是", " ")

func memoryQueryTokens(query string) map[string]bool {
	tokens := queryTokens(memoryQuestionWords.Replace(query))
	for token := range tokens {
		if memoryStopWords[token] {
			delete(tokens, token)
		}
	}
	// Single-letter languages and punctuation-bearing names are useful technical
	// queries. They remain distinct in exact matching and in stored dedup keys.
	for _, part := range strings.Fields(strings.ToLower(query)) {
		if part == "c" || part == "c++" || part == "c#" {
			tokens[part] = false
		}
	}
	return tokens
}
func memoryTokenMatch(text, token string, han bool) bool {
	if han {
		return strings.Contains(text, token)
	}
	if strings.ContainsAny(token, "+#") {
		for _, part := range strings.FieldsFunc(text, func(r rune) bool {
			return unicode.Is(unicode.Han, r) || !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '#' && r != '_'
		}) {
			if part == token {
				return true
			}
		}
		return false
	}
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) || !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if part == token {
			return true
		}
	}
	return strings.Contains(token, "_") && strings.Contains(text, token)
}

// ExplainMemoryMatch gates on meaningful coverage before any project/session
// preference. Neither kind=rule nor previous deliveries provide relevance.
func ExplainMemoryMatch(m core.MemoryEntry, query string) (*core.MemoryMatch, int) {
	tokens := memoryQueryTokens(query)
	if len(tokens) == 0 {
		return nil, 0
	}
	title, content, aliases := strings.ToLower(m.Title), strings.ToLower(m.Content), strings.ToLower(strings.Join(m.Aliases, "\n"))
	matches := []string{}
	fields := map[string]bool{}
	score := 0
	anchorHits := 0
	for token, han := range tokens {
		hit, anchored := false, false
		for _, field := range []struct {
			name, text string
			weight     int
		}{{"title", title, 6}, {"content", content, 2}, {"aliases", aliases, 4}} {
			if memoryTokenMatch(field.text, token, han) {
				fields[field.name] = true
				score += field.weight
				hit = true
				anchored = anchored || field.name != "content"
			}
		}
		if hit {
			matches = append(matches, token)
		}
		if anchored {
			anchorHits++
		}
	}
	// Long task descriptions contain unrelated work clauses. Require independent
	// local evidence, not half of the entire task; short queries stay strict.
	if len(matches) == 0 || len(tokens) > 1 && (len(matches) < 2 || len(tokens) <= 8 && len(matches)*2 < len(tokens) || len(tokens) > 8 && anchorHits < 2 && len(matches) < 3) {
		return nil, 0
	}
	phrase := strings.ToLower(strings.TrimSpace(query))
	if len(phrase) >= 3 {
		if strings.Contains(title, phrase) {
			score += 12
		} else if strings.Contains(content, phrase) {
			score += 4
		}
	}
	if len(matches) == len(tokens) {
		score += 4
	}
	sort.Strings(matches)
	where := []string{}
	for _, name := range []string{"title", "content", "aliases"} {
		if fields[name] {
			where = append(where, name)
		}
	}
	if len(matches) > 12 {
		matches = matches[:12]
	}
	return &core.MemoryMatch{Method: "keyword", Fields: where, MatchedTerms: matches}, score
}

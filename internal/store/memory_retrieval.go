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

// memoryQueryConcepts groups query tokens by the word or Han run they came
// from: the bigrams of one Chinese word (浏览器 -> 浏览, 览器) are one piece of
// evidence, not two independent matches.
func memoryQueryConcepts(query string, tokens map[string]bool) [][]string {
	concepts, seen := [][]string{}, map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(memoryQuestionWords.Replace(query)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		runes := []rune(word)
		for i := 0; i < len(runes); {
			start, han := i, unicode.Is(unicode.Han, runes[i])
			for i < len(runes) && unicode.Is(unicode.Han, runes[i]) == han {
				i++
			}
			concept := []string{}
			for token := range queryTokens(string(runes[start:i])) {
				if _, ok := tokens[token]; ok && !seen[token] {
					seen[token] = true
					concept = append(concept, token)
				}
			}
			if len(concept) > 0 {
				concepts = append(concepts, concept)
			}
		}
	}
	for token := range tokens { // e.g. c++ / c#, added outside word runs
		if !seen[token] {
			concepts = append(concepts, []string{token})
		}
	}
	return concepts
}

// conceptEvidence reports how many concepts have a matched token and the
// largest number of matched tokens inside one concept.
func conceptEvidence(concepts [][]string, matched map[string]bool) (hit, strongest int) {
	for _, concept := range concepts {
		n := 0
		for _, token := range concept {
			if matched[token] {
				n++
			}
		}
		if n > 0 {
			hit++
		}
		strongest = max(strongest, n)
	}
	return hit, strongest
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
	stem := memoryStem(token)
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) || !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if part == token || stem != token && memoryStem(part) == stem {
			return true
		}
	}
	return strings.Contains(token, "_") && strings.Contains(text, token)
}

// memoryStem folds common English inflections (persisted/persists ->
// persist) for ordinary lowercase words only. Identifiers with digits, "_",
// or short words are never changed, so technical names keep exact matching.
func memoryStem(word string) string {
	if len(word) < 5 || strings.IndexFunc(word, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0 {
		return word
	}
	for _, suffix := range []string{"ing", "ed", "es", "s"} {
		if strings.HasSuffix(word, suffix) && len(word)-len(suffix) >= 4 && !strings.HasSuffix(word, "ss") {
			return word[:len(word)-len(suffix)]
		}
	}
	return word
}

type compiledMemoryQuery struct {
	tokens   map[string]bool
	concepts [][]string
	phrase   string
	terms    []string
}

func compileMemoryQuery(query string) compiledMemoryQuery {
	tokens := memoryQueryTokens(query)
	q := compiledMemoryQuery{tokens: tokens, phrase: strings.ToLower(strings.TrimSpace(query))}
	if len(tokens) > 0 {
		q.concepts = memoryQueryConcepts(query, tokens)
	}
	if len(tokens) <= 256 {
		for token := range tokens {
			q.terms = append(q.terms, memoryStem(token))
		}
	}
	return q
}

// ExplainMemoryMatch gates on meaningful coverage before any project/session
// preference. Neither kind=rule nor previous deliveries provide relevance.
func ExplainMemoryMatch(m core.MemoryEntry, query string) (*core.MemoryMatch, int) {
	return compileMemoryQuery(query).match(m)
}

func (q compiledMemoryQuery) match(m core.MemoryEntry) (*core.MemoryMatch, int) {
	tokens := q.tokens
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
	// A query naming several things needs evidence for more than one of them:
	// "浏览器 登录 保存" must not match on 浏览器 alone. Long task text may rely on
	// one strongly matched clause (three or more tokens of the same run).
	if concepts := q.concepts; len(concepts) >= 2 {
		matched := make(map[string]bool, len(matches))
		for _, token := range matches {
			matched[token] = true
		}
		hit, strongest := conceptEvidence(concepts, matched)
		if len(tokens) <= 8 && hit < 2 || len(tokens) > 8 && hit < 2 && strongest < 3 {
			return nil, 0
		}
	}
	phrase := q.phrase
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

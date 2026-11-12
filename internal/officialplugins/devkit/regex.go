package devkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

type regexMatch struct {
	Start  int               `json:"start"`
	End    int               `json:"end"`
	Text   string            `json:"text"`
	Groups []string          `json:"groups"`
	Named  map[string]string `json:"named"`
}

type regexResult struct {
	Matched           bool         `json:"matched"`
	Count             int          `json:"count"`
	Matches           []regexMatch `json:"matches"`
	Truncated         bool         `json:"truncated"`
	Replaced          *string      `json:"replaced,omitempty"`
	ReplacedTruncated *bool        `json:"replaced_truncated,omitempty"`
}

func regexTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Pattern    string  `json:"pattern"`
		Text       *string `json:"text"`
		Flags      string  `json:"flags"`
		MaxMatches *int    `json:"max_matches"`
		Replace    *string `json:"replace"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	text, err := textArg("text", a.Text)
	if err != nil {
		return nil, err
	}
	if len(a.Pattern) == 0 || len(a.Pattern) > 4000 || utf8.RuneCountInString(a.Pattern) > 1000 {
		return nil, errors.New("pattern must contain 1–1000 characters")
	}
	if len(a.Flags) > 3 {
		return nil, errors.New("flags may contain only i, m, s (once each)")
	}
	seen := map[rune]bool{}
	for _, flag := range a.Flags {
		if !strings.ContainsRune("ims", flag) || seen[flag] {
			return nil, errors.New("flags may contain only i, m, s (once each)")
		}
		seen[flag] = true
	}
	limit, err := intArg("max_matches", a.MaxMatches, 20, 1, 100)
	if err != nil {
		return nil, err
	}
	if a.Replace != nil {
		if _, err := textArg("replace", a.Replace); err != nil {
			return nil, err
		}
	}
	pattern := a.Pattern
	if a.Flags != "" {
		pattern = "(?" + a.Flags + ")" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		message, _ := clipRunes(err.Error(), 180)
		return nil, fmt.Errorf("%s; Go RE2 does not support lookaround or backreferences", message)
	}
	if re.NumSubexp() > 32 {
		return nil, errors.New("pattern exceeds 32 capture groups")
	}
	// At most 65537 matches with 33 pairs each: bounded to ~35 MiB on 64-bit.
	indices := re.FindAllStringSubmatchIndex(text, -1)
	result := regexResult{Matched: len(indices) > 0, Count: len(indices), Matches: []regexMatch{}, Truncated: len(indices) > limit}
	// Bound all displayed match/group/named strings together, including duplicate
	// named values. Combined with replacement, worst-case JSON stays <768 KiB.
	budget := 16 << 10
	display := func(s string) string {
		s, clipped := clipRunes(s, 500)
		if clipped {
			result.Truncated = true
		}
		s, clipped = clipBytes(s, budget)
		if clipped {
			result.Truncated = true
		}
		budget -= len(s)
		return s
	}
	for i, index := range indices {
		if i >= limit {
			break
		}
		m := regexMatch{Start: index[0], End: index[1], Text: display(text[index[0]:index[1]]), Groups: []string{}, Named: map[string]string{}}
		for group := 1; group < len(index)/2; group++ {
			value := ""
			if index[2*group] >= 0 {
				value = text[index[2*group]:index[2*group+1]]
			}
			m.Groups = append(m.Groups, display(value))
			if name := re.SubexpNames()[group]; name != "" {
				m.Named[name] = display(value)
			}
		}
		result.Matches = append(result.Matches, m)
	}
	if a.Replace != nil {
		if int64(len(*a.Replace))*int64(len(indices)) > 4_000_000 {
			return nil, errors.New("replacement work exceeds 4 million template-bytes × matches; narrow the request")
		}
		replacement, truncated := replaceBounded(re, text, indices, *a.Replace)
		result.Replaced = &replacement
		result.ReplacedTruncated = &truncated
	}
	return result, nil
}

type replaceToken struct {
	literal string
	group   int
}

// Compile the Go replacement syntax once, then stream to a bounded buffer.
// Calling ReplaceAllString/ExpandString directly permits quadratic expansion.
func replacementTokens(re *regexp.Regexp, template string) []replaceToken {
	var tokens []replaceToken
	literal := func(s string) {
		if s != "" {
			tokens = append(tokens, replaceToken{literal: s, group: -1})
		}
	}
	for len(template) > 0 {
		i := strings.IndexByte(template, '$')
		if i < 0 {
			literal(template)
			break
		}
		literal(template[:i])
		template = template[i+1:]
		if strings.HasPrefix(template, "$") {
			literal("$")
			template = template[1:]
			continue
		}
		braced := strings.HasPrefix(template, "{")
		start := 0
		if braced {
			start = 1
		}
		end := start
		for end < len(template) {
			c, size := utf8.DecodeRuneInString(template[end:])
			if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' {
				end += size
			} else {
				break
			}
		}
		if end == start || braced && (end == len(template) || template[end] != '}') {
			literal("$")
			continue
		}
		name := template[start:end]
		consumed := end
		if braced {
			consumed++
		}
		template = template[consumed:]
		group, err := strconv.Atoi(name)
		if err != nil || len(name) > 1 && name[0] == '0' {
			group = re.SubexpIndex(name)
		}
		if group >= 0 && group <= re.NumSubexp() {
			tokens = append(tokens, replaceToken{group: group})
		}
	}
	return tokens
}

func replaceBounded(re *regexp.Regexp, text string, indices [][]int, template string) (string, bool) {
	tokens := replacementTokens(re, template)
	var b strings.Builder
	truncated := false
	add := func(s string) {
		if truncated {
			return
		}
		part, cut := clipBytes(s, maxTextBytes-b.Len())
		b.WriteString(part)
		truncated = cut
	}
	end := 0
	for _, index := range indices {
		add(text[end:index[0]])
		for _, token := range tokens {
			if truncated {
				break
			}
			if token.group < 0 {
				add(token.literal)
			} else if start := index[2*token.group]; start >= 0 {
				add(text[start:index[2*token.group+1]])
			}
		}
		end = index[1]
		if truncated {
			break
		}
	}
	add(text[end:])
	return b.String(), truncated
}

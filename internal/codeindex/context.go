package codeindex

import (
	"context"
	"path"
	"slices"
	"strings"
	"unicode"
)

const (
	MinContextBudgetTokens     = 512
	DefaultContextBudgetTokens = 4000
	MaxContextBudgetTokens     = 12000
	maxContextHardBytes        = 48 * 1024
)

var validContextSections = []string{
	"definitions",
	"references",
	"config",
	"implementations",
	"related_tests",
	"snippets",
}

type ContextRequest struct {
	Query        string           `json:"query"`
	Path         string           `json:"path,omitempty"`
	Include      []string         `json:"include,omitempty"`
	BudgetTokens int              `json:"budget_tokens,omitempty"`
	TokenCounter func(string) int `json:"-"`
}

type ContextItem struct {
	Path       string `json:"path"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Symbol     string `json:"symbol,omitempty"`
	Snippet    string `json:"snippet"`
	Reason     string `json:"reason"`
	Version    string `json:"version"`
	Confidence string `json:"confidence"`
}

type ContextSection struct {
	Kind  string        `json:"kind"`
	Items []ContextItem `json:"items"`
}

type ContextResponse struct {
	Sections   []ContextSection `json:"sections"`
	BudgetUsed int              `json:"budget_used"`
	Estimate   bool             `json:"estimate"`
	Truncated  bool             `json:"truncated"`
}

type scoredCandidate struct {
	section string
	score   int
	item    ContextItem
}

func (x *Index) BuildContext(ctx context.Context, w Workspace, req ContextRequest) (ContextResponse, error) {
	query := strings.TrimSpace(req.Query)
	if w.FS == nil || query == "" || len(query) > 1024 {
		return ContextResponse{}, ErrInvalid
	}
	budget := req.BudgetTokens
	if budget == 0 {
		budget = DefaultContextBudgetTokens
	}
	if budget < MinContextBudgetTokens || budget > MaxContextBudgetTokens {
		return ContextResponse{}, ErrInvalid
	}
	wantSections := validContextSections
	if len(req.Include) > 0 {
		wantSections = nil
		for _, sec := range req.Include {
			if !slices.Contains(validContextSections, sec) {
				return ContextResponse{}, ErrInvalid
			}
			if !slices.Contains(wantSections, sec) {
				wantSections = append(wantSections, sec)
			}
		}
	}
	start := strings.TrimSpace(req.Path)
	if start != "" {
		start = path.Clean(start)
		if !valid(start) {
			return ContextResponse{}, ErrInvalid
		}
	}
	docs, scanTruncated, err := x.scan(ctx, w, start)
	if err != nil {
		return ContextResponse{}, err
	}

	terms := queryTerms(query)
	if len(terms) == 0 {
		return ContextResponse{}, ErrInvalid
	}
	wantSet := map[string]bool{}
	for _, s := range wantSections {
		wantSet[s] = true
	}

	var candidates []scoredCandidate
	matchedDirs := map[string]bool{}
	matchedSymbols := map[string]bool{}

	for _, doc := range docs {
		isTest := isTestFile(doc.path)
		isCfg := isConfigFile(doc.path)
		for _, def := range doc.defs {
			score, reason, conf := scoreSymbolMatch(query, terms, def)
			if score == 0 {
				continue
			}
			sec := "definitions"
			if isTest {
				sec = "related_tests"
				score = min(score, 45)
			}
			if !wantSet[sec] {
				continue
			}
			matchedDirs[path.Dir(doc.path)] = true
			matchedSymbols[def.name] = true
			if def.qualified != "" {
				matchedSymbols[def.qualified] = true
			}
			end := min(def.endLine, def.startLine+45)
			candidates = append(candidates, scoredCandidate{
				section: sec,
				score:   score,
				item: ContextItem{
					Path:       doc.path,
					Start:      def.startLine,
					End:        end,
					Symbol:     def.qualified,
					Snippet:    doc.sliceLines(def.startLine, end),
					Reason:     reason,
					Version:    doc.version,
					Confidence: conf,
				},
			})
		}
		if isCfg && wantSet["config"] {
			if score := lexicalScore(doc.text, doc.path, terms); score > 0 {
				end := min(len(doc.lines), 40)
				candidates = append(candidates, scoredCandidate{
					section: "config",
					score:   45 + min(score, 10),
					item: ContextItem{
						Path:       doc.path,
						Start:      1,
						End:        end,
						Snippet:    doc.sliceLines(1, end),
						Reason:     "config_match",
						Version:    doc.version,
						Confidence: "medium",
					},
				})
			}
		}
	}

	for _, doc := range docs {
		isTest := isTestFile(doc.path)
		inMatchedDir := matchedDirs[path.Dir(doc.path)]
		if wantSet["references"] || (isTest && wantSet["related_tests"]) {
			seenLine := map[int]bool{}
			for _, ref := range doc.refs {
				if !matchedSymbols[ref.name] && !matchesAnyTermExact(ref.name, terms) {
					continue
				}
				if seenLine[ref.line] {
					continue
				}
				seenLine[ref.line] = true
				sec := "references"
				score := 60
				reason := "reference"
				if ref.isCall {
					score, reason = 70, "direct_call"
				}
				if isTest {
					sec = "related_tests"
					score = 42
					reason = "test_reference"
				}
				if !wantSet[sec] {
					continue
				}
				sLine := max(1, ref.line-3)
				eLine := min(len(doc.lines), ref.line+5)
				conf := "medium"
				if ref.source == "go_ast" && ref.isCall {
					conf = "high"
				}
				candidates = append(candidates, scoredCandidate{
					section: sec,
					score:   score,
					item: ContextItem{
						Path:       doc.path,
						Start:      sLine,
						End:        eLine,
						Symbol:     ref.name,
						Snippet:    doc.sliceLines(sLine, eLine),
						Reason:     reason,
						Version:    doc.version,
						Confidence: conf,
					},
				})
			}
		}
		if inMatchedDir && !isTest && !isConfigFile(doc.path) && wantSet["implementations"] {
			if score := lexicalScore(doc.text, doc.path, terms); score > 0 {
				sLine, eLine := bestLexicalWindow(doc.lines, terms)
				candidates = append(candidates, scoredCandidate{
					section: "implementations",
					score:   50 + min(score, 10),
					item: ContextItem{
						Path:       doc.path,
						Start:      sLine,
						End:        eLine,
						Snippet:    doc.sliceLines(sLine, eLine),
						Reason:     "same_module_implementation",
						Version:    doc.version,
						Confidence: "medium",
					},
				})
			}
		}
		if wantSet["snippets"] {
			if score := lexicalScore(doc.text, doc.path, terms); score > 0 {
				sLine, eLine := bestLexicalWindow(doc.lines, terms)
				candidates = append(candidates, scoredCandidate{
					section: "snippets",
					score:   20 + min(score, 15),
					item: ContextItem{
						Path:       doc.path,
						Start:      sLine,
						End:        eLine,
						Snippet:    doc.sliceLines(sLine, eLine),
						Reason:     "lexical_match",
						Version:    doc.version,
						Confidence: "low",
					},
				})
			}
		}
	}

	candidates = dedupCandidates(candidates)
	slices.SortFunc(candidates, compareCandidates)

	estimate := req.TokenCounter == nil
	countTokens := req.TokenCounter
	if countTokens == nil {
		countTokens = estimateTokens
	}
	hardBytes := min(maxContextHardBytes, budget*4)

	// Per-section reservation pass, then greedy fill.
	selected := map[int]bool{}
	usedTokens := 0
	usedBytes := 0
	truncated := scanTruncated

	perSecCap := max(budget/max(len(wantSections), 1), 256)
	secUsed := map[string]int{}
	tryPick := func(idx int, checkSecCap bool) bool {
		if selected[idx] {
			return false
		}
		c := candidates[idx]
		itemBytes := len(c.item.Snippet) + len(c.item.Path) + len(c.item.Symbol) + 64
		itemToks := max(countTokens(c.item.Snippet)+16, 1)
		if checkSecCap && secUsed[c.section]+itemToks > perSecCap && secUsed[c.section] > 0 {
			return false
		}
		if usedTokens+itemToks > budget || usedBytes+itemBytes > hardBytes {
			truncated = true
			return false
		}
		selected[idx] = true
		usedTokens += itemToks
		usedBytes += itemBytes
		secUsed[c.section] += itemToks
		return true
	}

	for i := range candidates {
		tryPick(i, true)
	}
	for i := range candidates {
		tryPick(i, false)
	}

	bySec := map[string][]ContextItem{}
	for i, c := range candidates {
		if selected[i] {
			bySec[c.section] = append(bySec[c.section], c.item)
		}
	}
	var sections []ContextSection
	for _, kind := range wantSections {
		if items := bySec[kind]; len(items) > 0 {
			sections = append(sections, ContextSection{Kind: kind, Items: items})
		}
	}
	return ContextResponse{
		Sections:   sections,
		BudgetUsed: usedTokens,
		Estimate:   estimate,
		Truncated:  truncated,
	}, nil
}

func compareCandidates(a, b scoredCandidate) int {
	if a.score != b.score {
		return b.score - a.score
	}
	if c := strings.Compare(a.item.Path, b.item.Path); c != 0 {
		return c
	}
	if a.item.Start != b.item.Start {
		return a.item.Start - b.item.Start
	}
	return strings.Compare(a.item.Symbol, b.item.Symbol)
}

func dedupCandidates(in []scoredCandidate) []scoredCandidate {
	slices.SortFunc(in, compareCandidates)
	var out []scoredCandidate
	for _, cand := range in {
		overlapped := false
		for i := range out {
			if out[i].item.Path != cand.item.Path {
				continue
			}
			if cand.item.Start <= out[i].item.End+1 && cand.item.End >= out[i].item.Start-1 {
				overlapped = true
				break
			}
		}
		if !overlapped {
			out = append(out, cand)
		}
	}
	return out
}

func queryTerms(q string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			t := strings.ToLower(cur.String())
			if len(t) >= 2 && !slices.Contains(out, t) {
				out = append(out, t)
			}
			cur.Reset()
		}
	}
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func scoreSymbolMatch(rawQuery string, terms []string, def definition) (int, string, string) {
	nq := normalizeSymbolQuery(rawQuery)
	if def.qualified == nq || def.name == nq {
		return 100, "exact_symbol", "high"
	}
	lname := strings.ToLower(def.name)
	lqual := strings.ToLower(def.qualified)
	for _, t := range terms {
		if lname == t || lqual == t {
			return 95, "exact_symbol", "high"
		}
	}
	hits := 0
	for _, t := range terms {
		if strings.Contains(lqual, t) {
			hits++
		}
	}
	if hits > 0 {
		return 80 + min(hits*3, 10), "definition_match", "medium"
	}
	return 0, "", ""
}

func matchesAnyTermExact(name string, terms []string) bool {
	low := strings.ToLower(name)
	for _, t := range terms {
		if low == t {
			return true
		}
	}
	return false
}

func lexicalScore(text, filePath string, terms []string) int {
	lowText := strings.ToLower(text)
	lowPath := strings.ToLower(filePath)
	score := 0
	for _, t := range terms {
		if strings.Contains(lowPath, t) {
			score += 5
		}
		if strings.Contains(lowText, t) {
			score += 3
		}
	}
	return score
}

func bestLexicalWindow(lines []string, terms []string) (int, int) {
	if len(lines) == 0 {
		return 1, 1
	}
	bestLine, bestScore := 1, -1
	for i, line := range lines {
		low := strings.ToLower(line)
		s := 0
		for _, t := range terms {
			if strings.Contains(low, t) {
				s++
			}
		}
		if s > bestScore {
			bestScore = s
			bestLine = i + 1
		}
	}
	return max(1, bestLine-4), min(len(lines), bestLine+12)
}

func isTestFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	return strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") ||
		strings.HasSuffix(base, "test.java") ||
		strings.HasSuffix(base, "test.kt") ||
		strings.Contains(strings.ToLower(p), "/test/") ||
		strings.Contains(strings.ToLower(p), "/__tests__/")
}

func isConfigFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch base {
	case "go.mod", "go.sum", "package.json", "tsconfig.json", "makefile", "dockerfile",
		"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts":
		return true
	}
	ext := strings.ToLower(path.Ext(base))
	return ext == ".json" || ext == ".yaml" || ext == ".yml" || ext == ".toml"
}

func estimateTokens(s string) int {
	// Conservative approximation (~3 bytes per token) to avoid undercounting CJK/code.
	return (len(s) + 2) / 3
}

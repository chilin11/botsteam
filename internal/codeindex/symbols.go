package codeindex

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
)

const (
	MaxSymbolNames = 32
	MaxSymbolChars = 32768
)

type SymbolRequest struct {
	File           string   `json:"file"`
	Symbols        []string `json:"symbols"`
	IncludeCallers bool     `json:"include_callers"`
	IncludeCallees bool     `json:"include_callees"`
	MaxAnswerChars int      `json:"max_answer_chars,omitempty"`
}

type SymbolLocation struct {
	Name      string `json:"name"`
	Qualified string `json:"qualified,omitempty"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type SymbolReference struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Kind       string `json:"kind"` // "call", "reference", "syntax_candidate"
	Snippet    string `json:"snippet,omitempty"`
	Source     string `json:"source"`
	Confidence string `json:"confidence"`
}

type SymbolRecord struct {
	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	Path         string            `json:"path,omitempty"`
	StartLine    int               `json:"start_line,omitempty"`
	EndLine      int               `json:"end_line,omitempty"`
	Body         string            `json:"body,omitempty"`
	Callers      []SymbolReference `json:"callers,omitempty"`
	Callees      []string          `json:"callees,omitempty"`
	CalleesState string            `json:"callees_status,omitempty"`
	Candidates   []SymbolLocation  `json:"candidates,omitempty"`
	Ambiguous    bool              `json:"ambiguous,omitempty"`
	Source       string            `json:"source"`
	Confidence   string            `json:"confidence"`
	Truncated    bool              `json:"truncated,omitempty"`
	Version      string            `json:"version,omitempty"`
}

type SymbolResponse struct {
	Symbols   []SymbolRecord `json:"symbols"`
	Truncated bool           `json:"truncated,omitempty"`
}

func normalizeSymbolQuery(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "(*", "")
	s = strings.ReplaceAll(s, "*(", "")
	s = strings.ReplaceAll(s, ")", "")
	s = strings.TrimPrefix(s, "*")
	return strings.TrimSpace(s)
}

func (d *document) sliceLines(start, end int) string {
	if len(d.lines) == 0 {
		return ""
	}
	if start < 1 {
		start = 1
	}
	if end < start {
		end = start
	}
	if start > len(d.lines) {
		return ""
	}
	if end > len(d.lines) {
		end = len(d.lines)
	}
	return strings.Join(d.lines[start-1:end], "\n")
}

func (x *Index) ReadSymbols(ctx context.Context, w Workspace, req SymbolRequest) (SymbolResponse, error) {
	if w.FS == nil || len(req.Symbols) == 0 || len(req.Symbols) > MaxSymbolNames {
		return SymbolResponse{}, ErrInvalid
	}
	maxChars := req.MaxAnswerChars
	if maxChars <= 0 {
		maxChars = MaxSymbolChars
	}
	if maxChars > MaxSymbolChars {
		maxChars = MaxSymbolChars
	}
	query := sourceQuery{}
	for _, raw := range req.Symbols {
		name := normalizeSymbolQuery(raw)
		if name == "" {
			return SymbolResponse{}, ErrInvalid
		}
		query.symbols = append(query.symbols, name)
	}
	var targets []*document
	var allDocs []*document
	var partial bool
	var err error
	if strings.TrimSpace(req.File) != "" {
		file := path.Clean(strings.TrimSpace(req.File))
		if !valid(file) || file == "." || w.hidden(file, false) {
			return SymbolResponse{}, ErrUnavailable
		}
		// Verify file passes workspace ignore/visibility checks.
		paths, _, err := w.paths(ctx, file)
		if ctx.Err() != nil {
			return SymbolResponse{}, ctx.Err()
		}
		if err != nil || len(paths) == 0 {
			return SymbolResponse{}, ErrUnavailable
		}
		doc, err := x.read(ctx, w, file)
		if err != nil {
			return SymbolResponse{}, err
		}
		targets = []*document{doc}
		if req.IncludeCallers {
			allDocs, partial, err = x.scanSources(ctx, w, query)
			if err != nil {
				return SymbolResponse{}, err
			}
		}
	} else {
		allDocs, partial, err = x.scanSources(ctx, w, query)
		if err != nil {
			return SymbolResponse{}, err
		}
		targets = allDocs
	}

	type match struct {
		doc *document
		def definition
	}

	remaining := maxChars
	resp := SymbolResponse{Symbols: make([]SymbolRecord, 0, len(req.Symbols)), Truncated: partial}
	for _, q := range query.symbols {
		if ctx.Err() != nil {
			return SymbolResponse{}, ctx.Err()
		}
		var exactQual, shortMatches []match
		for _, doc := range targets {
			for _, def := range doc.defs {
				if def.qualified == q {
					exactQual = append(exactQual, match{doc, def})
				} else if def.name == q {
					shortMatches = append(shortMatches, match{doc, def})
				}
			}
		}
		matches := exactQual
		if len(matches) == 0 {
			matches = shortMatches
		}
		slices.SortFunc(matches, func(a, b match) int {
			if c := strings.Compare(a.doc.path, b.doc.path); c != 0 {
				return c
			}
			if a.def.startLine != b.def.startLine {
				return a.def.startLine - b.def.startLine
			}
			return strings.Compare(a.def.qualified, b.def.qualified)
		})
		if len(matches) == 0 {
			resp.Symbols = append(resp.Symbols, SymbolRecord{
				Name:       q,
				Source:     "builtin_index",
				Confidence: "none",
			})
			continue
		}
		if len(matches) > 1 {
			cands := make([]SymbolLocation, 0, min(len(matches), 16))
			for _, m := range matches[:min(len(matches), 16)] {
				cands = append(cands, SymbolLocation{
					Name:      m.def.name,
					Qualified: m.def.qualified,
					Kind:      m.def.kind,
					Path:      m.doc.path,
					StartLine: m.def.startLine,
					EndLine:   m.def.endLine,
				})
			}
			rec := SymbolRecord{
				Name:       q,
				Ambiguous:  true,
				Candidates: cands,
				Source:     matches[0].def.source,
				Confidence: "ambiguous",
				Truncated:  len(matches) > len(cands),
			}
			resp.Symbols = append(resp.Symbols, rec)
			if rec.Truncated {
				resp.Truncated = true
			}
			continue
		}

		m := matches[0]
		body := m.doc.sliceLines(m.def.startLine, m.def.endLine)
		truncated := false
		if len(body) > remaining {
			body = truncateUTF8(body, remaining)
			truncated = true
			resp.Truncated = true
		}
		remaining -= len(body)
		if remaining < 0 {
			remaining = 0
		}

		conf := "high"
		if m.def.source != "go_ast" || m.doc.partial {
			conf = "medium"
		}
		rec := SymbolRecord{
			Name:       m.def.qualified,
			Kind:       m.def.kind,
			Path:       m.doc.path,
			StartLine:  m.def.startLine,
			EndLine:    m.def.endLine,
			Body:       body,
			Source:     m.def.source,
			Confidence: conf,
			Truncated:  truncated,
			Version:    m.doc.version,
		}
		if req.IncludeCallees {
			if m.def.hasBody && (m.def.source == "go_ast" || m.def.source == "js_syntax") && !m.doc.partial {
				rec.Callees = slices.Clone(m.def.callees)
				rec.CalleesState = "available"
			} else {
				rec.CalleesState = "unavailable"
			}
		}
		if req.IncludeCallers {
			const limit = 32
			rec.Callers = findSymbolCallers(allDocs, m.doc, m.def, limit+1)
			if len(rec.Callers) > limit {
				rec.Callers = rec.Callers[:limit]
				resp.Truncated = true
			}
		}
		resp.Symbols = append(resp.Symbols, rec)
	}
	return resp, nil
}

func findSymbolCallers(docs []*document, target *document, def definition, limit int) []SymbolReference {
	var out []SymbolReference
	seen := map[string]bool{}
	for _, doc := range docs {
		for _, ref := range doc.refs {
			if ref.name != def.name && ref.name != def.qualified {
				continue
			}
			// Skip self-declaration line.
			if doc.path == target.path && ref.line >= def.startLine && ref.line <= def.endLine && !ref.isCall {
				continue
			}
			kind := "reference"
			conf := "medium"
			if ref.isCall {
				if ref.source == "go_ast" {
					kind, conf = "call", "high"
				} else {
					kind, conf = "syntax_candidate", "low"
				}
			} else if ref.source != "go_ast" {
				kind, conf = "syntax_candidate", "low"
			}
			key := doc.path + ":" + strconv.Itoa(ref.line) + ":" + kind
			if seen[key] {
				continue
			}
			seen[key] = true
			snippet := ""
			if ref.line >= 1 && ref.line <= len(doc.lines) {
				snippet = truncateUTF8(strings.TrimSpace(doc.lines[ref.line-1]), 160)
			}
			out = append(out, SymbolReference{
				Path:       doc.path,
				Line:       ref.line,
				Kind:       kind,
				Snippet:    snippet,
				Source:     ref.source,
				Confidence: conf,
			})
		}
	}
	slices.SortFunc(out, func(a, b SymbolReference) int {
		if a.Kind != b.Kind {
			return refKindRank(a.Kind) - refKindRank(b.Kind)
		}
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func refKindRank(kind string) int {
	switch kind {
	case "call":
		return 0
	case "reference":
		return 1
	default:
		return 2
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	for maxBytes > 0 && (s[maxBytes]&0xc0) == 0x80 {
		maxBytes--
	}
	return s[:maxBytes]
}

package engine

import (
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"unicode"

	"botsteam/internal/permissions"
)

// Only relative, non-sensitive paths and line coordinates may leave a file result.
type ToolItem struct {
	Path   string `json:"path"`
	Lines  string `json:"lines,omitempty"`
	Status string `json:"status"`
}

func (item ToolItem) Safe() bool {
	p := item.Path
	if len(p) > 512 || !fs.ValidPath(p) || p == "." || strings.ContainsAny(p, "\\:") || strings.IndexFunc(p, unicode.IsControl) >= 0 || permissions.ClassifyPath(p) != permissions.PathNormal || activityRedact(p) != p {
		return false
	}
	if len(item.Lines) > 256 || strings.Trim(item.Lines, "0123456789-, ") != "" {
		return false
	}
	switch item.Status {
	case "requested", "ok", "partial", "error", "test", "match", "changed":
		return true
	}
	return false
}

func linePair(start, end int) string {
	if start < 1 || end < start || end > 1<<30 {
		return ""
	}
	if start == end {
		return strconv.Itoa(start)
	}
	return strconv.Itoa(start) + "-" + strconv.Itoa(end)
}

func toolItems(name string, input map[string]json.RawMessage, text string, out map[string]any, args map[string]string) {
	var rows []ToolItem
	budget := 4096
	add := func(path, lines, status string) {
		item := ToolItem{path, lines, status}
		if !item.Safe() {
			return
		}
		for _, r := range rows {
			if item == r {
				return
			}
		}
		data, _ := json.Marshal(item)
		if len(rows) >= 32 || len(data)+1 > budget {
			out["itemsClipped"] = true
			return
		}
		budget -= len(data) + 1
		rows = append(rows, item)
	}
	if len(text) > 2<<20 {
		text = ""
	}
	switch name {
	case "read_batch":
		var result struct {
			Items []struct {
				Path, Status string
				Index        *int
				Truncated    bool
				Ranges       []struct{ Start, End int }
			}
		}
		if text != "" && json.Unmarshal([]byte(text), &result) == nil && len(result.Items) <= 16 {
			for i, item := range result.Items {
				if item.Index == nil || *item.Index != i {
					continue
				}
				status := "error"
				if item.Status == "ok" {
					status = "ok"
					if item.Truncated {
						status = "partial"
					}
				}
				var lines []string
				for _, r := range item.Ranges[:min(16, len(item.Ranges))] {
					if pair := linePair(r.Start, r.End); pair != "" {
						lines = append(lines, pair)
					}
				}
				add(item.Path, strings.Join(lines, ", "), status)
			}
		}
		if len(rows) == 0 {
			var files []struct {
				Path   string
				Ranges [][2]int
			}
			if json.Unmarshal(input["files"], &files) == nil && len(files) <= 16 {
				for _, f := range files {
					var lines []string
					for _, r := range f.Ranges[:min(len(f.Ranges), 16)] {
						if pair := linePair(r[0], r[1]); pair != "" {
							lines = append(lines, pair)
						}
					}
					add(f.Path, strings.Join(lines, ", "), "requested")
				}
			}
		}
	case "test_impact":
		var files []string
		if json.Unmarshal(input["files"], &files) == nil {
			for _, f := range files {
				add(f, "", "requested")
			}
		}
		var result struct {
			Tests []string `json:"direct_tests"`
		}
		if text != "" && json.Unmarshal([]byte(text), &result) == nil {
			for _, f := range result.Tests {
				add(f, "", "test")
			}
		}
	case "git_inspect":
		var fields, safe []string
		if json.Unmarshal(input["include"], &fields) == nil && len(fields) <= 5 {
			for _, f := range fields {
				switch f {
				case "branch", "status", "diff_stat", "recent_commits", "untracked":
					safe = append(safe, f)
				}
			}
			if len(safe) > 0 {
				args["include"] = strings.Join(safe, ", ")
			}
		}
	case "apply_patch":
		var versions []struct{ Path string }
		if json.Unmarshal(input["expected_versions"], &versions) == nil && len(versions) <= 8 {
			for _, v := range versions {
				add(v.Path, "", "requested")
			}
		}
	case "code_query":
		var result struct {
			Symbols []struct {
				Path      string
				Start     int `json:"start_line"`
				End       int `json:"end_line"`
				Truncated bool
			}
		}
		if text != "" && json.Unmarshal([]byte(text), &result) == nil {
			for _, sym := range result.Symbols {
				status := "match"
				if sym.Truncated {
					status = "partial"
				}
				add(sym.Path, linePair(sym.Start, sym.End), status)
			}
		}
		var q struct{ File string }
		if len(rows) == 0 && json.Unmarshal(input["args"], &q) == nil {
			add(q.File, "", "requested")
		}
	case "code_context":
		var result struct {
			Sections []struct {
				Items []struct {
					Path       string
					Start, End int
				}
			}
		}
		if text != "" && json.Unmarshal([]byte(text), &result) == nil {
			for _, sec := range result.Sections {
				for _, item := range sec.Items {
					add(item.Path, linePair(item.Start, item.End), "match")
				}
			}
		}
	}
	if len(rows) > 0 {
		out["toolItems"] = rows
	}
}

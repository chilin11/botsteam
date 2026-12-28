package codequery

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"botsteam/internal/codeindex"
)

// Request contains the upstream tool name and its JSON arguments, not an executable or command line.
type Request struct {
	Operation string          `json:"operation"`
	Args      json.RawMessage `json:"args"`
}
type Result struct {
	Text       string                   `json:"text,omitempty"`
	Truncated  bool                     `json:"truncated,omitempty"`
	Results    []Result                 `json:"results,omitempty"` // go_batch only; request order, shared byte budget
	Symbols    []codeindex.SymbolRecord `json:"symbols,omitempty"` // read_symbol only
	PoolReused *bool                    `json:"pool_reused,omitempty"`
}

const maxInput = 16 << 10
const maxText = 32 << 10

type args = map[string]any
type plan struct {
	name  string
	argv  []string
	args  args
	calls []toolCall
}

// Accept only an exact, bounded subset of each server's tools/list schema.
// Never forward unvalidated raw JSON (including duplicate or case-folded keys).
func prepare(root string, q Request) (plan, error) {
	var p plan
	if len(q.Args) > maxInput {
		return p, errors.New("code query arguments exceed 16 KiB")
	}
	if q.Operation == "go_batch" {
		return prepareGoBatch(root, q.Args)
	}
	a, err := decodeFields[any](q.Args)
	if err != nil {
		return p, err
	}
	for _, value := range a {
		if value == nil {
			return p, errors.New("invalid argument value")
		}
	}
	var fields string
	switch q.Operation {
	case "go_symbol_references":
		fields = "file symbol"
	case "go_search":
		fields = "query"
	case "go_package_api":
		fields = "packagePaths"
	case "find_symbol":
		fields = "name_path_pattern relative_path depth include_body include_info substring_matching include_kinds exclude_kinds max_matches max_answer_chars"
	case "find_referencing_symbols":
		fields = "name_path relative_path include_kinds exclude_kinds max_answer_chars"
	case "get_symbols_overview":
		fields = "relative_path depth max_answer_chars"
	case "find_code":
		fields = "pattern language max_results output_format"
	case "find_code_by_rule":
		fields = "yaml max_results output_format"
	default:
		return p, errors.New("unsupported code query operation")
	}
	for k := range a {
		if !slices.Contains(strings.Fields(fields), k) {
			return p, errors.New("unsupported argument for " + q.Operation)
		}
	}
	bad := func(k string) error { return fmt.Errorf("invalid or missing argument %s for %s", k, q.Operation) }
	text := func(k string, max int) (string, error) {
		s, ok := a[k].(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > max || strings.ContainsRune(s, 0) {
			return "", bad(k)
		}
		return s, nil
	}
	for _, k := range strings.Fields(fields) {
		switch k {
		case "query", "symbol", "name_path", "name_path_pattern", "pattern", "yaml":
			limit := 512
			if k == "pattern" || k == "yaml" {
				limit = 8192
			}
			s, e := text(k, limit)
			if e != nil {
				return p, e
			}
			if k == "symbol" {
				ids := strings.Split(s, ".")
				if len(ids) > 3 {
					return p, bad(k)
				}
				for _, id := range ids {
					if !token.IsIdentifier(id) {
						return p, bad(k)
					}
				}
			}
		case "language":
			if _, ok := a[k]; ok {
				s, e := text(k, 40)
				if e != nil || !language.MatchString(s) {
					return p, bad(k)
				}
			}
		case "output_format":
			if v, ok := a[k]; ok && v != "text" && v != "json" {
				return p, bad(k)
			}
		case "include_body", "include_info", "substring_matching":
			if v, ok := a[k]; ok {
				if _, ok := v.(bool); !ok {
					return p, bad(k)
				}
			}
		case "relative_path", "file":
			if k == "relative_path" && q.Operation == "find_symbol" && (a[k] == nil || a[k] == "") {
				delete(a, k)
				continue
			}
			s, e := text(k, 4096)
			if e != nil {
				return p, e
			}
			path, e := projectPath(root, s, k == "file")
			if e != nil {
				return p, bad(k)
			}
			st, e := os.Stat(path)
			if e != nil || !(st.Mode().IsRegular() || (q.Operation == "find_symbol" && st.IsDir())) {
				return p, bad(k)
			}
			if k == "relative_path" {
				rel, _ := filepath.Rel(root, path)
				a[k] = filepath.ToSlash(rel)
			} else {
				a[k] = path
			}
		case "packagePaths":
			vs, ok := a[k].([]any)
			if !ok || len(vs) == 0 || len(vs) > 16 {
				return p, bad(k)
			}
			module := modulePath(root)
			if module == "" {
				return p, errors.New("go_package_api requires a go.mod at the project root")
			}
			for _, v := range vs {
				s, ok := v.(string)
				if !ok || len(s) > 512 || !importPath.MatchString(s) || (s != module && !strings.HasPrefix(s, module+"/")) {
					return p, bad(k)
				}
				sub := strings.TrimPrefix(strings.TrimPrefix(s, module), "/")
				if sub == "" {
					sub = "."
				}
				path, e := projectPath(root, sub, false)
				if e != nil {
					return p, bad(k)
				}
				if st, e := os.Stat(path); e != nil || !st.IsDir() {
					return p, bad(k)
				}
			}
		case "include_kinds", "exclude_kinds":
			if val, ok := a[k]; ok {
				vs, ok := val.([]any)
				if !ok || len(vs) > 26 {
					return p, bad(k)
				}
				for _, v := range vs {
					if !integer(v, 1, 26) {
						return p, bad(k)
					}
				}
			}
		case "max_results", "max_matches", "max_answer_chars", "depth":
			lo, hi, def := 1, 100, 32
			switch k {
			case "depth":
				lo, hi, def = 0, 4, 0
			case "max_answer_chars":
				hi, def = maxText, maxText
			}
			if v, ok := a[k]; ok {
				if !integer(v, int64(lo), int64(hi)) {
					return p, bad(k)
				}
			} else if k != "depth" {
				a[k] = def
			}
		}
	}
	p.args = a
	switch q.Operation {
	case "go_search", "go_symbol_references", "go_package_api":
		p.name = "gopls"
		p.argv = []string{"mcp"}
	case "find_code", "find_code_by_rule":
		p.name = "ast-grep-server"
		a["project_folder"] = root
	default:
		p.name = "serena"
		p.argv = []string{"start-mcp-server", "--context", "ide", "--agent-interface", "tools", "--project", root, "--mode", "planning", "--enable-web-dashboard", "false", "--enable-gui-log-window", "false", "--open-web-dashboard", "false"}
	}
	return p, nil
}

var importPath = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9._~-]*(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$`)
var language = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*$`)

func integer(v any, min, max int64) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	i, e := n.Int64()
	return e == nil && i >= min && i <= max
}
func modulePath(root string) string {
	p, e := projectPath(root, "go.mod", false)
	if e != nil {
		return ""
	}
	st, e := os.Stat(p)
	if e != nil || !st.Mode().IsRegular() {
		return ""
	}
	f, e := os.Open(p)
	if e != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for s.Scan() {
		fs := strings.Fields(s.Text())
		if len(fs) >= 2 && fs[0] == "module" {
			return strings.Trim(fs[1], `"`)
		}
	}
	return ""
}

func projectPath(root, s string, absolute bool) (string, error) {
	invalid := errors.New("expected existing path within project (no traversal or symlinks)")
	if strings.ContainsAny(s, "\x00\r\n") || strings.Contains(filepath.ToSlash(s), "\\") || slices.Contains(strings.Split(filepath.ToSlash(s), "/"), "..") {
		return "", invalid
	}
	if filepath.IsAbs(s) {
		if !absolute {
			return "", invalid
		}
		var e error
		s, e = filepath.Rel(root, s)
		if e != nil {
			return "", invalid
		}
	}
	if !filepath.IsLocal(s) || strings.Contains(s, ":") {
		return "", invalid
	}
	p := filepath.Join(root, s)
	real, e := filepath.EvalSymlinks(p)
	if e != nil || real != p {
		return "", invalid
	}
	return p, nil
}

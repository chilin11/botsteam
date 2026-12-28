package codeindex

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type definition struct {
	name      string
	qualified string
	kind      string
	startLine int
	endLine   int
	exported  bool
	source    string
	callees   []string
	hasBody   bool
}

type reference struct {
	name   string
	line   int
	isCall bool
	source string
}

func (d *document) parseGo() {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, d.path, d.text, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		d.partial = true
	}
	if file == nil {
		return
	}
	if file.Name != nil {
		d.pkg = file.Name.Name
	}
	d.goImports(file)
	lineOf := func(pos token.Pos) int {
		if !pos.IsValid() {
			return 1
		}
		return fset.Position(pos).Line
	}
	for _, decl := range file.Decls {
		switch node := decl.(type) {
		case *ast.FuncDecl:
			if node.Name == nil {
				continue
			}
			name := node.Name.Name
			kind := "function"
			qualified := name
			if node.Recv != nil && len(node.Recv.List) > 0 {
				kind = "method"
				if recv := recvTypeName(node.Recv.List[0].Type); recv != "" {
					qualified = recv + "." + name
				}
			}
			start := lineOf(node.Pos())
			if node.Doc != nil && node.Doc.Pos().IsValid() {
				start = lineOf(node.Doc.Pos())
			}
			end := lineOf(node.End())
			var callees []string
			if node.Body != nil {
				callees = collectGoCallees(node.Body)
			}
			d.defs = append(d.defs, definition{
				name:      name,
				qualified: qualified,
				kind:      kind,
				startLine: start,
				endLine:   end,
				exported:  ast.IsExported(name),
				source:    "go_ast",
				callees:   callees,
				hasBody:   node.Body != nil,
			})
		case *ast.GenDecl:
			for _, spec := range node.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name == nil {
						continue
					}
					kind := "type"
					switch s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					start := lineOf(s.Pos())
					if s.Doc != nil && s.Doc.Pos().IsValid() {
						start = lineOf(s.Doc.Pos())
					} else if len(node.Specs) == 1 && node.Doc != nil && node.Doc.Pos().IsValid() {
						start = lineOf(node.Doc.Pos())
					}
					d.defs = append(d.defs, definition{
						name:      s.Name.Name,
						qualified: s.Name.Name,
						kind:      kind,
						startLine: start,
						endLine:   lineOf(s.End()),
						exported:  ast.IsExported(s.Name.Name),
						source:    "go_ast",
					})
				case *ast.ValueSpec:
					kind := "var"
					if node.Tok == token.CONST {
						kind = "const"
					}
					for _, id := range s.Names {
						if id == nil || id.Name == "_" {
							continue
						}
						d.defs = append(d.defs, definition{
							name:      id.Name,
							qualified: id.Name,
							kind:      kind,
							startLine: lineOf(id.Pos()),
							endLine:   lineOf(s.End()),
							exported:  ast.IsExported(id.Name),
							source:    "go_ast",
						})
					}
				}
			}
		}
	}

	callNodes := map[ast.Node]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, qual := goCallTarget(call.Fun); name != "" {
			callNodes[call.Fun] = true
			line := lineOf(call.Pos())
			d.refs = append(d.refs, reference{name: name, line: line, isCall: true, source: "go_ast"})
			if qual != "" && qual != name {
				d.refs = append(d.refs, reference{name: qual, line: line, isCall: true, source: "go_ast"})
			}
		}
		return true
	})
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if callNodes[node] || node.Sel == nil {
				return true
			}
			d.refs = append(d.refs, reference{name: node.Sel.Name, line: lineOf(node.Sel.Pos()), source: "go_ast"})
		case *ast.Ident:
			if callNodes[node] || node.Name == "_" || len(node.Name) < 2 {
				return true
			}
			d.refs = append(d.refs, reference{name: node.Name, line: lineOf(node.Pos()), source: "go_ast"})
		}
		return true
	})
}

func (d *document) goImports(file *ast.File) {
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		if unq, err := strconv.Unquote(imp.Path.Value); err == nil && unq != "" {
			d.imports = appendUnique(d.imports, unq)
		}
	}
}

func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	default:
		return ""
	}
}

func goCallTarget(fun ast.Expr) (name, qualified string) {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name, f.Name
	case *ast.SelectorExpr:
		if f.Sel == nil {
			return "", ""
		}
		if x, ok := f.X.(*ast.Ident); ok {
			return f.Sel.Name, x.Name + "." + f.Sel.Name
		}
		return f.Sel.Name, ""
	case *ast.IndexExpr:
		return goCallTarget(f.X)
	case *ast.IndexListExpr:
		return goCallTarget(f.X)
	default:
		return "", ""
	}
}

func collectGoCallees(body *ast.BlockStmt) []string {
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name, qual := goCallTarget(call.Fun)
		if qual != "" {
			out = appendUnique(out, qual)
		} else if name != "" {
			out = appendUnique(out, name)
		}
		return true
	})
	slices.Sort(out)
	return out
}

var (
	jsImportFromRe = regexp.MustCompile(`(?:import|export)\s+[^;\n]*?\s+from\s+['"]([^'"]+)['"]`)
	jsImportBareRe = regexp.MustCompile(`import\s+['"]([^'"]+)['"]`)
	jsRequireRe    = regexp.MustCompile(`require\(\s*['"]([^'"]+)['"]\s*\)`)
	jsFuncRe       = regexp.MustCompile(`^\s*(export\s+(?:default\s+)?)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	jsClassRe      = regexp.MustCompile(`^\s*(export\s+(?:default\s+)?)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	jsVarFuncRe    = regexp.MustCompile(`^\s*(export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:async\s*)?(?:function\b|\([^)]*\)\s*=>|[A-Za-z_$][A-Za-z0-9_$]*\s*=>)`)
	jsTypeRe       = regexp.MustCompile(`^\s*(export\s+)?(?:interface|type)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	jsCallRe       = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	jsIdentRe      = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]{1,})\b`)
)

func (d *document) jsImports() {
	for _, re := range []*regexp.Regexp{jsImportFromRe, jsImportBareRe, jsRequireRe} {
		for _, m := range re.FindAllStringSubmatch(d.text, -1) {
			if len(m) > 1 && m[1] != "" {
				d.imports = appendUnique(d.imports, m[1])
			}
		}
	}
}

func (d *document) parseJS() {
	d.jsImports()
	code := jsCodeLines(d.text)
	braceBalance := 0
	for i, line := range code {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
			continue
		}
		var name, kind string
		var exported bool
		switch {
		case jsFuncRe.MatchString(line):
			m := jsFuncRe.FindStringSubmatch(line)
			exported, name, kind = strings.TrimSpace(m[1]) != "", m[2], "function"
		case jsClassRe.MatchString(line):
			m := jsClassRe.FindStringSubmatch(line)
			exported, name, kind = strings.TrimSpace(m[1]) != "", m[2], "class"
		case jsVarFuncRe.MatchString(line):
			m := jsVarFuncRe.FindStringSubmatch(line)
			exported, name, kind = strings.TrimSpace(m[1]) != "", m[2], "function"
		case jsTypeRe.MatchString(line):
			m := jsTypeRe.FindStringSubmatch(line)
			exported, name, kind = strings.TrimSpace(m[1]) != "", m[2], "type"
		}
		if name != "" && !isJSKeyword(name) {
			endLine, hasBody := findBraceEnd(code, i)
			var callees []string
			if hasBody && (kind == "function" || kind == "method") {
				callees = collectJSCallees(code[i:min(endLine, len(code))], name)
			}
			d.defs = append(d.defs, definition{
				name:      name,
				qualified: name,
				kind:      kind,
				startLine: lineNo,
				endLine:   endLine,
				exported:  exported,
				source:    "js_syntax",
				callees:   callees,
				hasBody:   hasBody,
			})
		}
		for _, m := range jsCallRe.FindAllStringSubmatch(trimmed, -1) {
			if !isJSKeyword(m[1]) && m[1] != name {
				d.refs = append(d.refs, reference{name: m[1], line: lineNo, isCall: true, source: "js_syntax"})
			}
		}
		for _, m := range jsIdentRe.FindAllStringSubmatch(trimmed, -1) {
			if !isJSKeyword(m[1]) {
				d.refs = append(d.refs, reference{name: m[1], line: lineNo, source: "js_syntax"})
			}
		}
		braceBalance += strings.Count(trimmed, "{") - strings.Count(trimmed, "}")
	}
	if braceBalance != 0 {
		d.partial = true
	}
}

func findBraceEnd(lines []string, startIdx int) (int, bool) {
	depth, params := 0, 0
	limit := min(len(lines), startIdx+400)
	for i := startIdx; i < limit; i++ {
		for _, r := range lines[i] {
			// Destructuring and default callbacks in the signature are not the body.
			if depth == 0 {
				switch r {
				case '(':
					params++
				case ')':
					if params > 0 {
						params--
					}
				case ';':
					if params == 0 {
						return i + 1, false
					}
				}
				if params > 0 {
					continue
				}
			}
			if r == '{' {
				depth++
			} else if r == '}' && depth > 0 {
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
		}
	}
	if depth > 0 {
		return limit, false
	}
	return startIdx + 1, false
}

func collectJSCallees(lines []string, self string) []string {
	var out []string
	for idx, line := range lines {
		for _, m := range jsCallRe.FindAllStringSubmatch(line, -1) {
			if idx == 0 && m[1] == self {
				continue
			}
			if !isJSKeyword(m[1]) {
				out = appendUnique(out, m[1])
			}
		}
	}
	slices.Sort(out)
	return out
}

func isJSKeyword(s string) bool {
	switch s {
	case "if", "for", "while", "switch", "catch", "return", "throw", "new",
		"typeof", "delete", "void", "yield", "await", "function", "class",
		"const", "let", "var", "import", "export", "default", "async", "try",
		"finally", "else", "case", "break", "continue", "true", "false",
		"null", "undefined", "this", "super", "extends", "implements",
		"interface", "type", "from", "of", "in", "as":
		return true
	}
	return false
}

func appendUnique(items []string, value string) []string {
	if slices.Contains(items, value) {
		return items
	}
	return append(items, value)
}

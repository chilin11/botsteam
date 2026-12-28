package codeindex

import (
	"context"
	"path"
	"slices"
	"strings"
)

type ImpactRequest struct {
	Files   []string `json:"files,omitempty"`
	Symbols []string `json:"symbols,omitempty"`
	Scope   string   `json:"scope,omitempty"` // "", "direct", "expanded"
}

type SuggestedCheck struct {
	Argv    []string `json:"argv"`
	Cwd     string   `json:"cwd"`
	Display string   `json:"display"`
	Reason  string   `json:"reason"`
}

type ImpactResponse struct {
	DirectTests         []string         `json:"direct_tests"`
	OmittedPackageTests int              `json:"omitted_package_tests,omitempty"`
	AffectedModules     []string         `json:"affected_modules"`
	SuggestedChecks     []SuggestedCheck `json:"suggested_checks"`
	Reasons             []string         `json:"reasons"`
	Confidence          string           `json:"confidence"`
	Incomplete          bool             `json:"incomplete"`
}

func (x *Index) TestImpact(ctx context.Context, w Workspace, req ImpactRequest) (ImpactResponse, error) {
	if w.FS == nil || len(req.Files) > 32 || len(req.Symbols) > MaxSymbolNames || (len(req.Files) == 0 && len(req.Symbols) == 0) {
		return ImpactResponse{}, ErrInvalid
	}
	if req.Scope != "" && req.Scope != "direct" && req.Scope != "expanded" {
		return ImpactResponse{}, ErrInvalid
	}
	var cleanFiles []string
	for _, raw := range req.Files {
		p := path.Clean(strings.TrimSpace(raw))
		if !valid(p) || p == "." || strings.HasPrefix(p, "-") {
			return ImpactResponse{}, ErrInvalid
		}
		if !slices.Contains(cleanFiles, p) {
			cleanFiles = append(cleanFiles, p)
		}
	}
	var cleanSyms []string
	for _, raw := range req.Symbols {
		s := normalizeSymbolQuery(raw)
		if s == "" {
			return ImpactResponse{}, ErrInvalid
		}
		if !slices.Contains(cleanSyms, s) {
			cleanSyms = append(cleanSyms, s)
		}
	}

	// A direct JS query needs the requested sources and potential JS tests, not
	// every binary, generated artifact and unrelated package in the repository.
	directJS := req.Scope != "expanded" && len(cleanFiles) > 0
	for _, file := range cleanFiles {
		directJS = directJS && isJSFile(strings.ToLower(path.Ext(file)))
	}
	if directJS {
		hide := w.Hide
		w.Hide = func(p string, dir bool) bool {
			if hide != nil && hide(p, dir) {
				return true
			}
			return !dir && path.Base(p) != ".gitignore" && !slices.Contains(cleanFiles, p) && !(isJSFile(strings.ToLower(path.Ext(p))) && isTestFile(p))
		}
	}
	docs, scanPartial, err := x.scanSources(ctx, w, sourceQuery{symbols: cleanSyms, files: cleanFiles, impact: true})
	if err != nil {
		return ImpactResponse{}, err
	}

	goModule := readGoModulePath(docs)
	docByPath := make(map[string]*document, len(docs))
	// A named file disambiguates a method shared by unrelated receivers.
	resolved := make(map[string]bool)
	for _, d := range docs {
		docByPath[d.path] = d
		if req.Scope != "expanded" && len(cleanSyms) != 0 && slices.Contains(cleanFiles, d.path) {
			for _, def := range d.defs {
				resolved[def.name], resolved[def.qualified] = true, true
			}
		}
	}
	targetFiles := slices.Clone(cleanFiles)
	for _, sym := range cleanSyms {
		if resolved[sym] {
			continue
		}
		for _, d := range docs {
			for _, def := range d.defs {
				if def.name == sym || def.qualified == sym {
					targetFiles = appendUnique(targetFiles, d.path)
					break
				}
			}
		}
	}
	exportedChanged := false

	var directTests []string
	var affectedModules []string
	var reasons []string
	if scanPartial {
		reasons = append(reasons, "index_partial")
	}
	var goTestDirs []string
	var nodeTests []string
	needsGradle := false
	needsBroadCheck := req.Scope == "expanded"
	unmapped := false

	changedGoImportPaths := map[string]bool{}
	changedStems := map[string]bool{}

	for _, f := range targetFiles {
		if docByPath[f] == nil {
			unmapped = true
			reasons = appendUnique(reasons, "source_unavailable:"+f)
		}
		if d := docByPath[f]; d != nil {
			for _, def := range d.defs {
				if def.exported {
					exportedChanged = true
					break
				}
			}
		}
		dir := path.Dir(f)
		ext := strings.ToLower(path.Ext(f))
		base := path.Base(f)
		stem := strings.TrimSuffix(base, ext)
		stem = strings.TrimSuffix(stem, "_test")
		if len(stem) >= 2 {
			changedStems[strings.ToLower(stem)] = true
		}

		switch {
		case base == "go.mod" || base == "go.sum" || base == "package.json" || base == "tsconfig.json":
			needsBroadCheck = true
			affectedModules = appendUnique(affectedModules, ".")
			reasons = appendUnique(reasons, "dependency_or_config_change:"+base)
		case ext == ".go":
			mod := dir
			if mod == "" {
				mod = "."
			}
			affectedModules = appendUnique(affectedModules, mod)
			goTestDirs = appendUnique(goTestDirs, goPkgArg(mod))
			if goModule != "" {
				if mod == "." {
					changedGoImportPaths[goModule] = true
				} else {
					changedGoImportPaths[goModule+"/"+mod] = true
				}
			}
			if strings.HasSuffix(base, "_test.go") {
				directTests = appendUnique(directTests, f)
				reasons = appendUnique(reasons, "modified_test:"+f)
			} else {
				reasons = appendUnique(reasons, "go_package:"+mod)
			}
		case isJSFile(ext):
			mod := topModuleDir(f)
			affectedModules = appendUnique(affectedModules, mod)
			if isTestFile(f) {
				directTests = appendUnique(directTests, f)
				nodeTests = appendUnique(nodeTests, f)
				reasons = appendUnique(reasons, "modified_js_test:"+f)
			} else {
				reasons = appendUnique(reasons, "js_module:"+mod)
			}
		case strings.HasPrefix(f, "android/") || ext == ".java" || ext == ".kt" || strings.HasPrefix(base, "build.gradle"):
			affectedModules = appendUnique(affectedModules, "android")
			needsGradle = true
			if isTestFile(f) {
				directTests = appendUnique(directTests, f)
			}
			reasons = appendUnique(reasons, "android_gradle_module")
		default:
			unmapped = true
			reasons = appendUnique(reasons, "unmapped_file:"+f)
		}
	}

	// Walk indexed docs to discover same-package tests, reverse imports, and symbol references.
	for _, d := range docs {
		dir := path.Dir(d.path)
		ext := strings.ToLower(path.Ext(d.path))

		// Reverse Go import dependencies.
		if ext == ".go" && len(changedGoImportPaths) > 0 {
			for _, imp := range d.imports {
				if changedGoImportPaths[imp] {
					affectedModules = appendUnique(affectedModules, dir)
					goTestDirs = appendUnique(goTestDirs, goPkgArg(dir))
					if strings.HasSuffix(d.path, "_test.go") {
						directTests = appendUnique(directTests, d.path)
					}
					reasons = appendUnique(reasons, "reverse_go_import:"+dir)
					break
				}
			}
		}

		// JS/TS tests matching changed stems or imports.
		if isJSFile(ext) && isTestFile(d.path) {
			lowPath := strings.ToLower(d.path)
			matched := false
			for stem := range changedStems {
				if strings.Contains(lowPath, stem) {
					matched = true
					break
				}
			}
			if !matched {
				for _, imp := range d.imports {
					lowImp := strings.ToLower(imp)
					for stem := range changedStems {
						if strings.Contains(lowImp, stem) {
							matched = true
							break
						}
					}
					if matched {
						break
					}
				}
			}
			if matched {
				directTests = appendUnique(directTests, d.path)
				nodeTests = appendUnique(nodeTests, d.path)
				reasons = appendUnique(reasons, "js_test_match:"+d.path)
			}
		}

		// Android unit tests matching changed stems.
		if (ext == ".java" || ext == ".kt") && isTestFile(d.path) && needsGradle {
			lowBase := strings.ToLower(path.Base(d.path))
			for stem := range changedStems {
				if strings.Contains(lowBase, stem) {
					directTests = appendUnique(directTests, d.path)
					break
				}
			}
		}

		// Direct references to requested symbols inside test files.
		if len(cleanSyms) > 0 && isTestFile(d.path) {
			for _, ref := range d.refs {
				if slices.Contains(cleanSyms, ref.name) {
					directTests = appendUnique(directTests, d.path)
					if ext == ".go" {
						goTestDirs = appendUnique(goTestDirs, goPkgArg(dir))
					} else if isJSFile(ext) {
						nodeTests = appendUnique(nodeTests, d.path)
					}
					reasons = appendUnique(reasons, "symbol_reference_in_test:"+d.path)
					break
				}
			}
		}
	}

	// Resolve all reverse imports first: a_test.go may precede z_import.go.
	var packageTests []string
	for _, d := range docs {
		if !strings.HasSuffix(d.path, "_test.go") || !slices.Contains(goTestDirs, goPkgArg(path.Dir(d.path))) || slices.Contains(directTests, d.path) {
			continue
		}
		if slices.Contains(targetFiles, strings.TrimSuffix(d.path, "_test.go")+".go") {
			directTests = append(directTests, d.path)
		} else {
			packageTests = append(packageTests, d.path)
		}
	}
	// Keep direct evidence and package commands; expanded lists every sibling.
	omitted := 0
	if req.Scope == "expanded" || len(directTests)+len(packageTests) <= 24 {
		directTests = append(directTests, packageTests...)
	} else {
		omitted = len(packageTests)
	}
	slices.Sort(directTests)
	slices.Sort(affectedModules)
	slices.Sort(goTestDirs)
	slices.Sort(nodeTests)
	slices.Sort(reasons)

	var checks []SuggestedCheck
	if len(goTestDirs) > 12 || len(nodeTests) > 12 {
		scanPartial = true
		reasons = append(reasons, "suggested_checks_capped")
	}
	if len(goTestDirs) > 0 {
		if len(goTestDirs) > 12 {
			goTestDirs = goTestDirs[:12]
		}
		argv := append([]string{"go", "test", "-race"}, goTestDirs...)
		checks = append(checks, SuggestedCheck{
			Argv:    argv,
			Cwd:     ".",
			Display: "Run targeted Go race tests for affected packages",
			Reason:  "affected_go_packages",
		})
	}
	if len(nodeTests) > 0 {
		if len(nodeTests) > 12 {
			nodeTests = nodeTests[:12]
		}
		argv := append([]string{"node", "--test"}, nodeTests...)
		checks = append(checks, SuggestedCheck{
			Argv:    argv,
			Cwd:     ".",
			Display: "Run targeted Node test files for affected JS/TS modules",
			Reason:  "affected_js_tests",
		})
	}
	if needsGradle {
		checks = append(checks, SuggestedCheck{
			Argv:    []string{"./gradlew", "testDebugUnitTest"},
			Cwd:     "android",
			Display: "Run Android Gradle unit tests",
			Reason:  "affected_android_module",
		})
	}
	if needsBroadCheck {
		checks = append(checks, SuggestedCheck{
			Argv:    []string{"npm", "run", "check"},
			Cwd:     ".",
			Display: "Run repository static checks",
			Reason:  "config_or_expanded_verification",
		})
	}

	incomplete := scanPartial || unmapped || len(checks) == 0
	conf := "high"
	if incomplete {
		conf = "low"
	} else if exportedChanged || len(directTests)+omitted == 0 {
		conf = "medium"
	}

	return ImpactResponse{
		DirectTests:         directTests,
		OmittedPackageTests: omitted,
		AffectedModules:     affectedModules,
		SuggestedChecks:     checks,
		Reasons:             reasons,
		Confidence:          conf,
		Incomplete:          incomplete,
	}, nil
}

func readGoModulePath(docs []*document) string {
	for _, d := range docs {
		if d.path != "go.mod" {
			continue
		}
		for _, line := range d.lines {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "module ") {
				return strings.TrimSpace(strings.TrimPrefix(line, "module "))
			}
		}
	}
	return ""
}

func goPkgArg(dir string) string {
	if dir == "" || dir == "." {
		return "."
	}
	return "./" + dir
}

func isJSFile(ext string) bool {
	switch ext {
	case ".js", ".jsx", ".ts", ".tsx", ".cjs", ".mjs", ".mts", ".cts":
		return true
	}
	return false
}

func topModuleDir(p string) string {
	if i := strings.IndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "."
}

package runlog

import (
	"fmt"
	"iter"
	"regexp"
	"strconv"
	"strings"
)

var (
	goPackage     = regexp.MustCompile(`^(ok|FAIL|\?)\s+(\S+)\s+(?:[0-9.]+s|\(cached\)|\[(?:no test files|build failed|setup failed)\])(?:\s+.*)?$`)
	goPosition    = regexp.MustCompile(`^.+\.go:\d+(?::\d+)?:\s+.+`)
	goFile        = regexp.MustCompile(`^[\w./@+-]+$`)
	gradleFailure = regexp.MustCompile(`^(?:> Task (:\S+) FAILED|Execution failed for task '(:[^']+)'\.?$)`)
	nodePass      = regexp.MustCompile(`^(?:ok \d+\b|[✔✓√]\s+|PASS\s+)`)
	nodeFail      = regexp.MustCompile(`^(?:not ok \d+\b|[✖×❯●]\s+|FAIL\s+|AssertionError[:\[]|Error: )`)
	nodeCount     = regexp.MustCompile(`^(?:#|ℹ) (pass|fail|skipped) (\d+)$`)
	suiteCounts   = regexp.MustCompile(`\b(\d+) (passed|failed|skipped)\b`)
)

func diagnostics(kind string, lines iter.Seq[string]) string {
	primary := excerpts{remaining: 7 << 10}
	details := excerpts{remaining: 8 << 10}
	var passed, skipped, failed, warnings int
	var seen, detail, footer bool
	tasks := make(map[string]bool)
	var pending excerpts
	var verbose bool
	for line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "[redacted ") {
			continue
		}
		switch kind {
		case "go_test":
			switch {
			case goPackage.MatchString(s):
				seen, detail = true, false
				switch s[0] {
				case 'o':
					passed++
				case '?':
					skipped++
				case 'F':
					failed++
					primary.add(s)
				}
			case strings.HasPrefix(s, "--- FAIL: "), strings.HasPrefix(s, "panic: "), strings.HasPrefix(s, "fatal error: "):
				seen, detail = true, true
				primary.add(s)
				if verbose && pending.Len() > 0 {
					details.add(strings.TrimSuffix(pending.String(), "\n"))
				}
				verbose = false
			case strings.HasPrefix(s, "=== "):
				verbose, detail = true, false
				pending = excerpts{remaining: 1536}
			case strings.HasPrefix(s, "--- PASS: "), strings.HasPrefix(s, "--- SKIP: "), s == "PASS", s == "FAIL":
				verbose, detail = false, false
			case verbose && s != line:
				pending.add(line)
			case goPosition.MatchString(s), strings.HasPrefix(s, "# "), strings.HasPrefix(s, "go: "):
				primary.add(s)
			case detail:
				details.add(line)
			case s != line: // verbose test output before the verdict
				if failure.MatchString(s) {
					details.add(line)
				}
			default:
				return ""
			}
		case "go_build":
			switch {
			case strings.HasPrefix(s, "go: downloading "), strings.HasPrefix(s, "go: finding "), strings.HasPrefix(s, "go: found "):
				continue
			case goPosition.MatchString(s), strings.HasPrefix(s, "go: "), strings.HasPrefix(s, "warning: "), strings.HasPrefix(s, "# warning"): 
				seen = true
				if strings.Contains(strings.ToLower(s), "warning:") || strings.HasPrefix(s, "# warning") {
					warnings++
				} else {
					failed++
				}
				primary.add(s)
			case strings.HasPrefix(s, "# "), goFile.MatchString(s):
			case s != line && seen:
				details.add(line)
			default:
				return ""
			}
		case "gradle":
			switch {
			case gradleFailure.MatchString(s):
				m := gradleFailure.FindStringSubmatch(s)
				name := m[1] + m[2]
				if len(tasks) >= 4096 && !tasks[name] {
					return ""
				}
				tasks[name] = true
				seen, detail = true, true
				primary.add(s)
			case strings.HasPrefix(s, "> Task "), strings.HasPrefix(s, "* Try:"), strings.HasPrefix(s, "* Exception is:"):
				detail = false
			case s == "* What went wrong:":
				detail = true
			case strings.HasPrefix(s, "Caused by:"), strings.HasPrefix(s, "e: "), strings.Contains(s, ": error:"), strings.HasPrefix(s, "FAILURE:"), strings.HasPrefix(s, "BUILD FAILED"):
				primary.add(s)
			case detail:
				details.add(line)
			}
		case "npm_test":
			switch {
			case nodeCount.MatchString(s):
				m := nodeCount.FindStringSubmatch(s)
				n, err := strconv.Atoi(m[2])
				if err != nil {
					return ""
				}
				switch m[1] {
				case "pass":
					passed = n
				case "fail":
					failed = n
				case "skipped":
					skipped = n
				}
				seen, detail, footer = true, false, true
			case strings.HasPrefix(s, "Tests:") || strings.HasPrefix(s, "Tests "):
				counts := suiteCounts.FindAllStringSubmatch(s, -1)
				if len(counts) == 0 {
					return ""
				}
				passed, failed, skipped = 0, 0, 0
				for _, m := range counts {
					n, err := strconv.Atoi(m[1])
					if err != nil {
						return ""
					}
					switch m[2] {
					case "passed":
						passed = n
					case "failed":
						failed = n
					case "skipped":
						skipped = n
					}
				}
				seen, detail, footer = true, false, true
			case nodeFail.MatchString(s):
				if !footer && !detail {
					failed++
				}
				seen, detail = true, true
				primary.add(s)
			case nodePass.MatchString(s):
				if !footer {
					if strings.Contains(s, "# SKIP") {
						skipped++
					} else {
						passed++
					}
				}
				seen, detail = true, false
			case strings.HasPrefix(s, "# Subtest:"), strings.HasPrefix(s, "Test Suites:"), strings.HasPrefix(s, "Test Files"), strings.HasPrefix(s, "1.."), strings.HasPrefix(s, "Snapshots:"), strings.HasPrefix(s, "Time:"), strings.HasPrefix(s, "Duration "):
				detail = false
			case detail:
				details.add(line)
			case s == "TAP version 13", strings.HasPrefix(s, "# "), strings.HasPrefix(s, "ℹ "), strings.HasPrefix(s, "> "), strings.HasPrefix(s, "RUN "), strings.HasPrefix(s, "Start at "), strings.HasPrefix(s, "Ran all test suites"), strings.HasPrefix(s, "⎯"), s != line:
			default:
				return ""
			}
		}
	}
	if !seen {
		return ""
	}
	var header string
	switch kind {
	case "go_test":
		header = fmt.Sprintf("go test packages: passed=%d skipped=%d failed=%d", passed, skipped, failed)
	case "npm_test":
		header = fmt.Sprintf("tests: passed=%d skipped=%d failed=%d", passed, skipped, failed)
	case "go_build":
		header = fmt.Sprintf("go build: diagnostics=%d warnings=%d", failed, warnings)
	case "gradle":
		header = fmt.Sprintf("Gradle: failed tasks=%d", len(tasks))
	}
	return header + "\n" + primary.render() + details.render()
}

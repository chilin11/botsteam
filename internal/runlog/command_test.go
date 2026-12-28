package runlog

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func commandLog(cmd, output string) Log {
	c := NewCommandCapture(cmd, nil)
	c.Write([]byte(output))
	return c.Finish()
}

func TestCommandSummaries(t *testing.T) {
	many := func(s string) string { return strings.Repeat(s, 100) }
	for _, tt := range []struct {
		cmd, kind, output, noise string
		want                     []string
	}{
		{"TMPDIR=/tmp go test -race ./...", "go_test", many("ok  \texample/noise\t(cached)\n") + "?   \texample/docs\t[no test files]\n--- FAIL: TestOne (0.01s)\n    x_test.go:42: bad answer\n        want 42\n--- FAIL: TestTwo (0.02s)\npanic: broken\ngoroutine 3 [running]:\nexample.TestTwo()\n\t/src/x_test.go:77 +0x21\nFAIL\texample/pkg\t0.02s\nFAIL\n", "example/noise", []string{"passed=100 skipped=1 failed=1", "TestOne", "x_test.go:42", "want 42", "TestTwo", "panic: broken", "example.TestTwo()", "x_test.go:77"}},
		{"node --test", "npm_test", "TAP version 13\n" + many("# Subtest: noise\nok 1 - noise\n  ---\n  duration_ms: 1\n  ...\n") + "not ok 101 - fails\n  ---\n  error: nope\n  stack: src/a.js:12:1\n  ...\n1..101\n# pass 100\n# fail 1\n", "noise", []string{"passed=100", "failed=1", "fails", "nope", "src/a.js:12"}},
		{"npm test", "npm_test", many("PASS src/noise.test.js\n") + "FAIL src/app.test.js\n  ● app handles errors\n    Expected: true\n    Received: false\nTests: 1 failed, 100 passed, 101 total\n", "noise", []string{"passed=100", "app.test.js", "app handles errors", "Received: false"}},
		{"npx vitest run", "npm_test", many(" ✓ noise.test.ts (1 test)\n") + " ❯ app.test.ts (1 test | 1 failed)\n × rejects bad input\nAssertionError: nope\n Tests  1 failed | 100 passed (101)\n", "noise", []string{"passed=100", "rejects bad input", "nope"}},
		{"git status --short", "git_status", many(" M src/app.go\n") + " M src/noise.go\n?? docs/a.md\nA  new.go\n", "noise", []string{".M src: 101", "untracked docs: 1", "A. .: 1", "src/app.go", "new.go"}},
		{"git diff --cached", "git_diff", "diff --git a/src/app.go b/src/app.go\nindex 123..456 100644\n--- a/src/app.go\n+++ b/src/app.go\n@@ -1,101 +1,102 @@\n" + many(" noise\n") + "-old\n+new\n+extra\n", "noise", []string{"files=1 +2 -1", "src/app.go", "@@ -1", "-old", "+new"}},
		{"./gradlew assembleDebug", "gradle", many("> Task :lib:noise UP-TO-DATE\n") + "> Task :app:compileDebugKotlin FAILED\nFAILURE: Build failed with an exception.\n* What went wrong:\nExecution failed for task ':app:compileDebugKotlin'.\n> Compilation error\n* Try:\n> Run with --info\nCaused by: java.io.IOException: disk full\n", "noise", []string{"failed tasks=1", ":app:compileDebugKotlin", "Compilation error", "disk full"}},
		{"go build -v ./...", "go_build", many("example/noise\n") + "# example/app\napp.go:10:4: undefined: Run\nwarning: deprecated flag\n", "noise", []string{"app.go:10:4: undefined: Run", "warning: deprecated"}},
		{"rg -n match src", "rg", many("src/main.go:42:match line\n") + "src/main.go:99:match noise\nsrc/other.go:1:match again\n", "noise", []string{"files=2 matches=102", "src/main.go: 101", "42:match line", "src/other.go:1"}},
		{"cat report.json", "json", `{"items":[` + strings.TrimSuffix(many(`{"name":"noise","id":2},`), ",") + `],"status":"ok"}`, "noise", []string{"documents=1", "arrays=1 items=100", "id, items, name, status"}},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			l := commandLog(tt.cmd, tt.output)
			if l.Kind != tt.kind || !l.Complete || !l.Truncated || len(l.Output) >= len(tt.output) || strings.Contains(l.Output, tt.noise) {
				t.Fatalf("unexpected summary: %.350s kind=%q complete=%v", l.Output, l.Kind, l.Complete)
			}
			for _, part := range tt.want {
				if !strings.Contains(l.Output, part) {
					t.Errorf("missing %q: %s", part, l.Output)
				}
			}
			if again := commandLog(tt.cmd, tt.output); again.Report != l.Report {
				t.Fatal("unstable report")
			}
		})
	}
}

func TestCommandFallback(t *testing.T) {
	ok := strings.Repeat("ok  \texample/foo\t0.05s\n", 1000)
	for _, cmd := range []string{"go test | head", "go test; date", "go test && go build", "go test $(date)", "go test\nrg test", "go test >file", "go testing", "other"} {
		if commandLog(cmd, ok).Report != captured(ok).Report {
			t.Errorf("recognized %q", cmd)
		}
	}
	for cmd, out := range map[string]string{"go test": ok + "unrelated output\n", "git status": "?? a\nnot status\n", "git diff": "diff --git a/a b/a\n@@ -1 +1 @@\n-a\n", "rg": "a:2:b\nbad\n", "go build": "unknown format\n", "npm test": "PASS x\nunknown format\n", "gradle build": "noise\n", "cat data.json": "{bad}\n"} {
		if commandLog(cmd, out).Report != captured(out).Report {
			t.Errorf("bad format %q", cmd)
		}
	}
}

func TestCommandSanitizedSpill(t *testing.T) {
	m, r, o := fixture(t)
	var live strings.Builder
	c := NewCommandCapture("go test ./...", func(s string, _ int, _ bool) { live.WriteString(s) })
	for _, s := range []string{"--- FAIL: TestSafe\n   api_", "key=private-value\n", `{"token":"private-json"}` + "\n", "{\n\"pass\\u0077ord\":\"private-multiline\"\n}\n", "fail_test.go:2: safe details\nFAIL\tproject\t0.01s\n"} {
		c.Write([]byte(s))
	}
	l := c.Finish()
	report := r.Save("test", l)
	if !report.Complete || !report.Redacted || report.Kind != "go_test" || !strings.HasPrefix(report.LogRef, Prefix) || !strings.Contains(report.Output, "safe details") {
		t.Fatal(report)
	}
	page, err := m.ReadLines(t.Context(), o, report.LogRef, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(live.String()+report.Output+fmt.Sprint(page), "private-") || live.String() != string(l.data) || !strings.Contains(fmt.Sprint(page), "redacted") {
		t.Fatal("unsafe or inconsistent projection")
	}
	for _, out := range []string{"{\"token\":\"private-json\"}\n", "{\n\"token\":\"private-multiline\"\n}\n"} {
		l := commandLog("cat data.json", out)
		if !l.Redacted || strings.Contains(l.Output+string(l.data), "private-") || l.Kind != "" {
			t.Fatal("restored withheld JSON")
		}
	}
}

func TestCommandLimitsAndConcurrency(t *testing.T) {
	_, r, _ := fixture(t)
	c := NewCommandCapture("rg -n word", nil)
	var wg sync.WaitGroup
	for n := range 100 {
		wg.Go(func() { fmt.Fprintf(c, "src/%d.go:1:%s\n", n, strings.Repeat("<&界>", 100)) })
	}
	wg.Wait()
	l := c.Finish()
	report := r.Save("rg", l)
	raw, _ := json.Marshal(report)
	if report.Kind != "rg" || !report.Complete || report.TotalLines != 100 || len(raw) > SummaryLimit || !utf8.ValidString(report.Output) {
		t.Fatal(report.Kind, len(raw), report.TotalLines)
	}
	for i, out := range []string{strings.Repeat("x", commandOutputRecordLimit+1), "token=\nnot safe\n", "{\n", strings.Repeat("a:1:"+strings.Repeat("a", 8192)+"\n", 512)} {
		l := commandLog("rg -n word", out)
		got := r.Save(fmt.Sprint(i), l)
		if got.Complete || got.LogRef != "" || !got.Truncated || got.Kind != "" {
			t.Fatal("incomplete log treated as complete", i)
		}
	}
}

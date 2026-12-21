package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDiagnosticGoPhysicalLocationAndPrivacy(t *testing.T) {
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "1")
	r := Check(t.Context(), Edit{Path: "src/file.go", Exact: true, After: "package p\n//line forged:999\nvar x = )\n"}, nil)
	if r.Status != "checked" || len(r.Errors) == 0 || r.Errors[0].Line != 3 || strings.Contains(fmt.Sprint(r), "forged") {
		t.Fatal(r)
	}
	for _, tc := range []struct{ path, after, reason string }{
		{"src/file.go", strings.Repeat("x", maxBytes+1), "limit"},
		{".env.go", "x", "private"}, {"dir/.npmrc", "x", "private"}, {"file.go", "\x00", "unsupported"}, {"file.go", "\xff", "unsupported"}, {"file.txt", "x", "unsupported"},
	} {
		if got := Check(t.Context(), Edit{Path: tc.path, After: tc.after, Exact: true}, nil); got.Status != "skipped" || got.Reason != tc.reason {
			t.Fatal(tc.path, got)
		}
	}
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "0")
	if got := Check(t.Context(), Edit{Path: "x.go", Exact: true}, nil); got.Reason != "disabled" {
		t.Fatal(got)
	}
}

func TestDiagnosticDeltaMultisetAndBudgets(t *testing.T) {
	issue := func(line int) Issue { return Issue{line, 2, "syntax", "expected operand"} }
	got := delta("go/parser", []Issue{issue(1), issue(3)}, []Issue{issue(5), issue(1), issue(2), issue(1)}, map[int]int{2: 1, 5: 3})
	if len(got.Errors) != 1 || got.Errors[0] != issue(1) {
		t.Fatal(got)
	}
	for _, n := range []int{1, 300} {
		var list []Issue
		for i := 25; i > 0; i-- {
			e := issue(i)
			e.Message = strings.Repeat("a", n)
			list = append(list, e)
		}
		got = delta("go/parser", nil, list, nil)
		raw, _ := json.Marshal(got)
		if !got.Truncated || len(raw) > 4096 || len(got.Errors) > 20 || got.Errors[0].Line != 1 || (n == 1 && len(got.Errors) != 20) || (n == 300 && len(got.Errors) >= 20) {
			t.Fatal(len(raw), len(got.Errors))
		}
	}
}

func TestDiagnosticSharedDeadlineAndBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		parse := func(ctx context.Context, src string) ([]Issue, string) {
			time.Sleep(1500 * time.Millisecond)
			return nil, ""
		}
		got := check(t.Context(), Edit{Existed: true}, nil, "slow", parse)
		if got.Reason != "timeout" || time.Since(start) != 2*time.Second {
			t.Fatal(got, time.Since(start))
		}
		synctest.Wait()
		if len(slots) != 1 {
			t.Fatal("timed-out worker lost its bound")
		}
		slots <- struct{}{}
		got = check(t.Context(), Edit{}, nil, "slow", parse)
		<-slots
		if got.Reason != "busy" {
			t.Fatal(got)
		}
		time.Sleep(2 * time.Second)
		if len(slots) != 0 {
			t.Fatal("worker slot leaked")
		}
	})
}

func TestDiagnosticExternalCancellation(t *testing.T) {
	if interpreter("python3") == "" {
		t.Skip("trusted Python unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, reason := external(ctx, "", "python3", "-I", "-S", "-B", "-c", `import time; time.sleep(5)`)
	if elapsed := time.Since(start); reason != "timeout" || elapsed >= 2*time.Second {
		t.Fatalf("cancelled parser: reason=%q elapsed=%s", reason, elapsed)
	}
}

func TestDiagnosticExternalParseOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "1")
	t.Setenv("PATH", dir)
	t.Setenv("NODE_OPTIONS", "--require=missing-preload")
	t.Setenv("PYTHONPATH", dir)
	t.Setenv("PYTHONHOME", dir)
	marker := filepath.ToSlash(filepath.Join(dir, "must-not-run"))
	for _, tc := range []struct{ path, good, bad string }{
		{"test.py", fmt.Sprintf("open(%q,'w').close()", marker), "if True\n  pass"},
		{"test.js", fmt.Sprintf("import fs from 'node:fs';fs.writeFileSync(%q,'x');", marker), "export const x = ;"},
		{"test.ts", fmt.Sprintf("import fs from 'node:fs';const x:string=%q;fs.writeFileSync(x,'x');", marker), "export const x: number = ;"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			edit := Edit{Path: tc.path, After: tc.good, Exact: true}
			got := Check(t.Context(), edit, nil)
			if got.Reason == "unavailable" || got.Reason == "unsupported" {
				t.Skip("trusted host parser unavailable")
			}
			if got.Status != "checked" || len(got.Errors) > 0 {
				t.Fatal(got)
			}
			edit.Existed = true
			edit.Before = tc.good
			edit.After = tc.bad
			got = Check(t.Context(), edit, nil)
			if got.Status != "checked" || len(got.Errors) != 1 || got.Errors[0].Line != 1 || got.Errors[0].Column < 1 {
				t.Fatal(got)
			}
		})
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("parser wrote files", files, err)
	}
}

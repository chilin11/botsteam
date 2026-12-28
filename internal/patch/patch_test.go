package patch

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func version(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func wrap(body string) string { return begin + "\n" + body + "\n" + end + "\n" }
func mustParse(t *testing.T, text string, expected ...ExpectedVersion) *Patch {
	t.Helper()
	p, err := Parse(text, expected)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRecheckEveryStaleTargetBeforeHunks(t *testing.T) {
	p := mustParse(t, wrap(`*** Update File: first
@@
-not present
+changed
*** Update File: src
*** Move to: dest
*** Delete File: removed
*** Add File: created
+new`), ExpectedVersion{"first", version("actual")}, ExpectedVersion{"src", version("old")}, ExpectedVersion{"dest", Missing}, ExpectedVersion{"removed", version("old")}, ExpectedVersion{"created", Missing})
	files := map[string]Snapshot{"first": {true, "actual"}, "src": {true, "secret"}, "dest": {true, "already exists"}, "removed": {}, "created": {true, "already here"}}
	ops, recheck, err := p.PlanWithRechecks(files)
	if ops != nil || err != ErrVersion || recheck.Path != "created" || !slices.Equal(recheck.Paths, []string{"created", "dest", "removed", "src"}) {
		t.Fatalf("ops=%v recheck=%+v err=%v", ops, recheck, err)
	}
	if _, first, err := p.PlanWithPath(files); first != recheck.Path || err != ErrVersion {
		t.Fatal(first, err)
	}
	files["dest"], files["created"], files["src"] = Snapshot{}, Snapshot{}, Snapshot{true, "old"}
	if ops, r, err := p.PlanWithRechecks(files); ops != nil || err != ErrVersion || r.Path != "removed" || r.Paths != nil {
		t.Fatal(ops, r, err)
	}
	files["removed"] = Snapshot{true, "old"}
	if ops, r, err := p.PlanWithRechecks(files); ops != nil || err != ErrNotFound || r.Path != "first" || r.Paths != nil {
		t.Fatal(ops, r, err)
	}
}

func TestPlan(t *testing.T) {
	text := wrap(`*** Update File: z
*** Move to: a
@@
 same
-old
+new
@@
-last
+final
*** End of File
*** Delete File: d
*** Add File: b
+你好
+
+*** End Patch
*** Update File: c
@@ section
-old
+fresh`)
	source := "same\r\nold\r\nlast\r\nother\r\nlast"
	before := "old\nsection\nold\n"
	versions := []ExpectedVersion{{"a", Missing}, {"b", Missing}, {"z", version(source)}, {"c", version(before)}, {"d", version("")}}
	p := mustParse(t, strings.ReplaceAll(text, "\n", "\r\n"), versions...)
	versions[0].Version = "changed"
	p.Paths()[0] = "changed"
	if paths := p.Paths(); !slices.Equal(paths, []string{"a", "b", "c", "d", "z"}) {
		t.Fatal(paths)
	}
	files := map[string]Snapshot{"a": {}, "b": {}, "z": {true, source}, "c": {true, before}, "d": {true, ""}}
	want := []Operation{{Add, "", "b", "你好\n\n*** End Patch\n"}, {Update, "c", "c", "old\nsection\nfresh\n"}, {Delete, "d", "", ""}, {Move, "z", "a", "same\r\nnew\r\nlast\r\nother\r\nfinal"}}
	for range 4 {
		t.Run("reuse", func(t *testing.T) {
			t.Parallel()
			ops, err := p.Plan(files)
			if err != nil || !slices.Equal(ops, want) {
				t.Fatalf("%#v %v", ops, err)
			}
			ops[0].Content = "changed"
		})
	}
}

func TestHunks(t *testing.T) {
	for _, tc := range []struct {
		name, source, body, want string
		err                      error
	}{
		{"overlapping", "x\nx\nx\n", "@@\n-x\n-x", "", ErrAmbiguous},
		{"duplicate", "x\ny\nx\n", "-x", "", ErrAmbiguous},
		{"spaces", " x \n", "@@\n-x", "", ErrNotFound},
		{"anchor duplicate", "fn\na\nfn\n", "@@ fn\n-a", "", ErrAmbiguous},
		{"anchor missing", "a\n", "@@ fn\n-a", "", ErrNotFound},
		{"eof mismatch", "a\nb\n", "@@\n-a\n*** End of File", "", ErrNotFound},
		{"unanchored insert", "a\n", "@@\n+b", "", ErrAmbiguous},
		{"no rematch", "old\n", "@@\n-old\n+new\n@@\n-new", "", ErrNotFound},
		{"out of order", "a\nb\n", "@@\n-b\n@@\n-a", "", ErrNotFound},
		{"mixed", "a\r\nb\nc\n", "@@\n a\n-b\n+B\n c", "a\r\nB\r\nc\n", nil},
		{"blank", "a\n\nb\n", "@@\n a\n\n-b\n+c", "a\n\nc\n", nil},
		{"append", "a", "@@\n+b\n+c\n*** End of File", "a\nb\nc", nil},
		{"empty", "", "@@\n+a", "a\n", nil},
		{"empty line", "a", "-a\n+", "\n", nil},
		{"insert before delete", "a", "+b\n-a", "b", nil},
		{"delete entire", "abc", "-abc", "", nil},
		{"suffix", "x\ny\nx\n", "@@\n-x\n+z\n*** End of File", "x\ny\nz\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParse(t, wrap(update+"x\n"+tc.body), ExpectedVersion{"x", version(tc.source)})
			got, err := p.ApplyToContent("x", tc.source)
			if err != tc.err || got != tc.want {
				t.Fatalf("got %q %v", got, err)
			}
		})
	}
}

func TestRejectPaths(t *testing.T) {
	for _, name := range []string{"", ".", "..", "/a", "a/../b", "./a", "a//b", "a/", "a/./b", `a\b`, `C:\a`, "C:a", "dir/a.", "dir/a ", " a", "a\tfile", "x:stream", "NUL.txt", "dir/cOm1", ".Git/config", "x/.botsteam/db", "a/.env.local", ".npmrc", "sub/AGENTS.override.md", "SYSTEM.MD", ".ssh/id_rsa", strings.Repeat("a", 256)} {
		for _, prefix := range []string{add, update + "x\n" + move} {
			if p, err := Parse(wrap(prefix+name), nil); p != nil || err != ErrPath {
				t.Errorf("%q: %v", name, err)
			}
		}
	}
	for _, body := range []string{add + "x\n" + del + "x", add + "x\n" + add + "X", del + "x\n" + add + "x/y", update + "x\n" + move + "x", update + "x\n" + move + "y\n" + update + "y\n" + move + "x", update + "x\n" + move + "y\n" + add + "y", update + "x\n" + move + "x/y", update + "x\n" + move + "z\n" + update + "y\n" + move + "z"} {
		if p, err := Parse(wrap(body), nil); p != nil || err != ErrConflict {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestVersions(t *testing.T) {
	text := wrap(update + "x\n" + move + "y")
	src := ExpectedVersion{"x", version("old")}
	dst := ExpectedVersion{"y", Missing}
	for _, bad := range [][]ExpectedVersion{nil, {src}, {dst}, {src, src}, {dst, dst}, {src, dst, dst}, {{"x", Missing}, dst}, {{"x", ""}, dst}, {{"x", strings.Repeat("g", 64)}, dst}, {src, {"y", version("")}}, {src, {"./y", Missing}}} {
		if p, err := Parse(text, bad); p != nil || err != ErrExpected {
			t.Error(err)
		}
	}
	for _, body := range []string{del + "x", update + "x\n-old", add + "x"} {
		if _, err := Parse(wrap(body), nil); err != ErrExpected {
			t.Error(err)
		}
	}
	p := mustParse(t, text, src, dst)
	for _, tc := range []struct {
		files map[string]Snapshot
		err   error
	}{
		{map[string]Snapshot{"x": {true, "old"}}, ErrSnapshot},
		{map[string]Snapshot{"x": {true, "old"}, "y": {true, ""}}, ErrVersion},
		{map[string]Snapshot{"x": {true, "old"}, "y": {false, "hidden"}}, ErrSnapshot},
		{map[string]Snapshot{"x": {true, "changed"}, "y": {}}, ErrVersion},
		{map[string]Snapshot{"x": {}, "y": {}}, ErrVersion},
		{map[string]Snapshot{"x": {true, "\x00"}, "y": {}}, ErrText},
	} {
		if ops, err := p.Plan(tc.files); ops != nil || err != tc.err {
			t.Error(ops, err)
		}
	}
	ops, err := p.Plan(map[string]Snapshot{"x": {true, "old"}, "y": {}})
	if err != nil || len(ops) != 1 || ops[0] != (Operation{Move, "x", "y", "old"}) {
		t.Fatal(ops, err)
	}
}

func TestLimits(t *testing.T) {
	body := update + "x\n" + move + "y"
	versions := []ExpectedVersion{{"x", version("")}, {"y", Missing}}
	for i := 0; i < MaxPaths-2; i++ {
		name := fmt.Sprint(i)
		body += "\n" + add + name
		versions = append(versions, ExpectedVersion{name, Missing})
	}
	mustParse(t, wrap(body), versions...)
	if _, err := Parse(wrap(body+"\n"+add+"z"), versions); err != ErrLimit {
		t.Error(err)
	}
	text := wrap(add + "x\n+")
	text = wrap(add + "x\n+" + strings.Repeat("a", MaxPatchBytes-len(text)))
	mustParse(t, text, ExpectedVersion{"x", Missing})
	if _, err := Parse(text+"\n", nil); err != ErrLimit {
		t.Error(err)
	}
	p := mustParse(t, wrap(update+"x\n@@\n+b\n"+eof), ExpectedVersion{"x", version("")})
	for _, size := range []int{MaxFileBytes, MaxFileBytes + 1} {
		if _, err := p.ApplyToContent("x", strings.Repeat("a", size)); err != ErrLimit {
			t.Error(err)
		}
	}
}

func TestMalformed(t *testing.T) {
	for _, text := range []string{"", begin + "\n" + end, wrap(add + "x\nabc"), wrap(del + "x\n-b"), wrap(move + "x"), wrap(update + "x"), wrap(update + "x\n@@"), wrap(update + "x\n@@\n unchanged"), wrap(update + "x\n@@bad\n+x"), wrap(update + "x\n@@\n+x\n" + eof + "\n@@\n+y"), wrap(add + "x\n+abc\rdef"), wrap(add+"x") + "extra"} {
		if _, err := Parse(text, nil); err != ErrSyntax {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, bad := range []string{"\xff", "\x00"} {
		if _, err := Parse(wrap(add+"x\n+"+bad), nil); err != ErrText {
			t.Error(err)
		}
	}
}

func TestNoPartialPlanOrContentLeak(t *testing.T) {
	p := mustParse(t, wrap(add+"a\n+secret\n"+update+"b\n-secret"), ExpectedVersion{"a", Missing}, ExpectedVersion{"b", version("other")})
	ops, err := p.Plan(map[string]Snapshot{"a": {}, "b": {true, "other"}})
	if ops != nil || err != ErrNotFound || strings.Contains(err.Error(), "secret") {
		t.Fatal(ops, err)
	}
	raw, err := json.Marshal([]any{p, Snapshot{true, "secret"}, Operation{Content: "secret"}})
	if err != nil || strings.Contains(string(raw), "secret") {
		t.Fatal(err)
	}
}

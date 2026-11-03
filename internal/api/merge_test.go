package api

import "testing"

func TestMerge3(t *testing.T) {
	base := "a\nb\nc\nd\ne\n"
	for _, tc := range []struct {
		name, ours, theirs, want string
		ok                       bool
	}{
		{"disjoint lines", "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", "A\nb\nc\nd\nE\n", true},
		{"insert and delete apart", "a\nnew\nb\nc\nd\ne\n", "a\nb\nc\ne\n", "a\nnew\nb\nc\ne\n", true},
		{"identical change", "a\nB\nc\nd\ne\n", "a\nB\nc\nd\ne\n", "a\nB\nc\nd\ne\n", true},
		{"same line differs", "a\nX\nc\nd\ne\n", "a\nY\nc\nd\ne\n", "", false},
		{"adjacent lines conflict", "a\nB\nc\nd\ne\n", "a\nb\nC\nd\ne\n", "", false},
		{"only theirs", base, "a\nb\nc\nd\ne\nf\n", "a\nb\nc\nd\ne\nf\n", true},
		{"only ours", "z\n" + base, base, "z\n" + base, true},
		{"both append differently", base + "x\n", base + "y\n", "", false},
	} {
		got, ok := merge3(base, tc.ours, tc.theirs)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%s: got %q ok=%v, want %q ok=%v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
	// Line endings and a missing final newline round-trip exactly.
	if got, ok := merge3("a\r\nb\r\nc", "A\r\nb\r\nc", "a\r\nb\r\nC"); !ok || got != "A\r\nb\r\nC" {
		t.Fatalf("CRLF merge: %q %v", got, ok)
	}
}

func TestMergeSaveRequiresExactBase(t *testing.T) {
	base := "one\ntwo\nthree\n"
	if _, ok := mergeSave(nil, fileVersion([]byte(base)), "ONE\ntwo\nthree\n", "one\ntwo\nTHREE\n"); ok {
		t.Fatal("merged without a base")
	}
	wrong := "other\n"
	if _, ok := mergeSave(&wrong, fileVersion([]byte(base)), "ONE\ntwo\nthree\n", "one\ntwo\nTHREE\n"); ok {
		t.Fatal("merged with a base that does not match the loaded version")
	}
	got, ok := mergeSave(&base, fileVersion([]byte(base)), "ONE\ntwo\nthree\n", "one\ntwo\nTHREE\n")
	if !ok || got != "ONE\ntwo\nTHREE\n" {
		t.Fatalf("merge: %q %v", got, ok)
	}
}

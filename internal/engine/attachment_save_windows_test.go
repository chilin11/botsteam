package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsAttachmentNamesAreCaseInsensitiveAndCreatable(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "up"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "up", "report.pdf"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	l := &localAttachmentSaver{root: root}
	taken, err := l.taken(context.Background(), "up")
	if err != nil {
		t.Fatal(err)
	}
	if got := freeAttachmentName("Report.PDF", taken); got != "Report (2).PDF" {
		t.Fatalf("case-only clash chose %q", got)
	}
	for in, want := range map[string]string{"CON": "_CON", "nul.txt": "_nul.txt", "Com1.log": "_Com1.log", `a<b>c:d"e|f?g*h.txt`: "a_b_c_d_e_f_g_h.txt",
		"name. ": "name", "console.txt": "console.txt", "report.pdf": "report.pdf"} {
		if got := windowsFileName(in); got != want {
			t.Errorf("windowsFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

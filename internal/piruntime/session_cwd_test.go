package piruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureSessionCWDRebuildsHeaderOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	if err := EnsureSessionDirectory(dir); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	old := filepath.Join(cwd, "moved-away") // need not exist anymore
	file := filepath.Join(dir, "selected.jsonl")
	fields := map[string]any{"type": "session", "version": 3, "id": "bt-fixture", "cwd": old,
		"timestamp": "2026-05-05T00:00:00Z", "parentSession": "unchanged"}
	header, _ := json.Marshal(fields)
	history := []byte("{\"type\":\"message\", \"text\":\"keep this exactly\"}\r\n{\"type\":\"compaction\",\"summary\":\"also keep\"}\n")
	fixture := append(append(header, '\n'), history...)
	if err := os.WriteFile(file, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSessionCWD(dir, file, "wrong-id", cwd); !errors.Is(err, ErrPrivateSessionCWD) {
		t.Fatalf("unexpected mismatched identity result: %v", err)
	}
	if read, err := os.ReadFile(file); err != nil || !bytes.Equal(read, fixture) {
		t.Fatalf("wrong ID changed the private session: %v", err)
	}
	if err := EnsureSessionCWD(dir, file, "bt-fixture", cwd); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	line, tail, _ := bytes.Cut(updated, []byte("\n"))
	fields["cwd"] = cwd
	wantHeader, _ := json.Marshal(fields)
	if !bytes.Equal(line, wantHeader) || !bytes.Equal(tail, history) {
		t.Fatalf("unexpected header or rewritten history: %s", updated)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureSessionCWD(dir, file, "bt-fixture", cwd); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(file); err != nil || !os.SameFile(before, after) {
		t.Fatalf("verification rewrote a matching session: %v", err)
	}
}

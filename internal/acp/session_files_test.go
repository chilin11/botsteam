package acp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/piruntime"
	"botsteam/internal/safefile"
)

func TestACPSessionFilesCreatesPrivateHistoryBeforeMarker(t *testing.T) {
	root := t.TempDir()
	sessions := filepath.Join(root, "sessions", "chat")
	b := &bridge{m: NewManager(root), cfg: piruntime.Config{SessionDir: sessions, SessionID: "bt-test", WorkDir: root}}
	sidecar, err := b.sessionFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := safefile.CheckPrivateDir(sessions); err != nil {
		t.Fatalf("ACP did not initialize a private session directory: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(sessions, "*_bt-test.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("session files: %v, %v", files, err)
	}
	file := files[0]
	if sidecar != b.m.sidecarPath(file) {
		t.Fatalf("sidecar = %q", sidecar)
	}
	st, err := os.Lstat(file)
	if err != nil || !safefile.PrivateRegular(file, st) {
		t.Fatalf("ACP session header is not a private regular file: %v", err)
	}
	raw, err := os.ReadFile(file)
	var header struct{ Type, ID, CWD string }
	if err != nil || json.Unmarshal(raw, &header) != nil || !bytes.HasSuffix(raw, []byte("\n")) || header.Type != "session" || header.ID != b.cfg.SessionID || header.CWD != root {
		t.Fatalf("bad session header: %q, %v", raw, err)
	}
	if err := piruntime.EnsureSessionDirectory(sessions); err != nil {
		t.Fatalf("later session marker cannot use the ACP directory: %v", err)
	}
	b.cfg.ACPResumeOnly = true
	if resumed, err := b.sessionFiles(); err != nil || resumed != sidecar {
		t.Fatalf("resume did not use the existing session: %q %v", resumed, err)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("resume rewrote the original header: %q %v", got, err)
	}
}

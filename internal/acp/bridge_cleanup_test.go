package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/piruntime"
)

// A successful session/new is already live in the agent's profile, even if
// the bridge cannot commit its resume sidecar. A later local/SSH launch must
// not revive it with the previous run's tools.
func TestFailedSidecarCommitClosesNativeSession(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	if err := piruntime.EnsureSessionDirectory(cfg.SessionDir); err != nil {
		t.Fatal(err)
	}
	cfg.SessionFile = filepath.Join(cfg.SessionDir, "fixture.jsonl")
	if err := os.Mkdir(m.sidecarPath(cfg.SessionFile), 0700); err != nil {
		t.Fatal(err)
	}
	if b, err := m.open(t.Context(), cfg, nil); err == nil {
		b.Stop(t.Context())
		t.Fatal("accepted an unwritable session sidecar")
	}
	var closed struct {
		SessionID string `json:"sessionId"`
	}
	raw, err := os.ReadFile(log + ".session_close")
	if err != nil || json.Unmarshal(raw, &closed) != nil || closed.SessionID != "sess-1" {
		t.Fatalf("failed startup left native session open: close=%s, err=%v", raw, err)
	}
	if m.Status().Running {
		t.Fatal("failed startup kept the account slot")
	}
}

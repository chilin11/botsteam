package acp

import (
	"io"
	"strings"
	"testing"

	"botsteam/internal/piruntime"
)

func TestReviewTransportFailsBeforeLocalLease(t *testing.T) {
	cfg := piruntime.Config{ProviderID: ProviderID, Env: map[string]string{"BOTSTEAM_REVIEW_ONLY": "1", "BOTSTEAM_READ_ONLY": "1"}}
	m := NewManager(t.TempDir())
	if _, err := m.Factory(nil)(t.Context(), cfg, io.Discard); err == nil || !strings.Contains(err.Error(), "native tool read-only enforcement unavailable") || m.accountBusy() {
		t.Fatal(err)
	}
	cfg.ACPRemoteSocket = "bound"
	if err := validateTransportMode(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.ACPBrowserSocket = "browser"
	if validateTransportMode(cfg) == nil {
		t.Fatal("accepted browser socket")
	}
	cfg = piruntime.Config{ProviderID: ProviderID, Env: map[string]string{"BOTSTEAM_READ_ONLY": "1"}}
	if err := validateTransportMode(cfg); err != nil {
		t.Fatal("ordinary ACP task blocked", err)
	}
}

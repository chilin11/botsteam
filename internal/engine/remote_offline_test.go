package engine

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/remotessh"
)

// The UI keys its "Reconnect SSH" action on this prefix; keep them in sync
// with web/ssh-recovery.js.
func TestRemoteOfflineSummaryNamesTheCause(t *testing.T) {
	got := remoteOfflineSummary("remote connection offline: dial tcp 192.0.2.1:22: i/o timeout")
	if !strings.HasPrefix(got, RemoteOfflineSummaryPrefix+": ") || !strings.Contains(got, "i/o timeout") || !strings.Contains(got, "Reconnect the SSH host") {
		t.Fatal(got)
	}
	if long := remoteOfflineSummary(strings.Repeat("x", 10000)); len(long) > 2048 || !strings.HasPrefix(long, RemoteOfflineSummaryPrefix) {
		t.Fatalf("unbounded summary: %d", len(long))
	}
}

func TestOfflineOrOnlyReplacesConnectivityFailures(t *testing.T) {
	offline := fmt.Errorf("%w: dial tcp: refused", remotessh.ErrOffline)
	if got := offlineOr(offline, offline.Error(), "fallback"); !strings.HasPrefix(got, RemoteOfflineSummaryPrefix) {
		t.Fatal(got)
	}
	if got := offlineOr(errors.New("model error"), "model error", "fallback"); got != "fallback" {
		t.Fatal(got)
	}
}

package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"botsteam/internal/acp"
)

func TestAntigravitySnapshotRedactsLocalIdentityAfterConsentRevocation(t *testing.T) {
	check, signed := time.Now(), true
	caps := acp.Capabilities{LocalAccount: "consent"}
	// The list was read while authorized. The final capability snapshot was
	// taken after a concurrent revocation; neither copy of identity may leak.
	status := acp.Status{Capabilities: caps, Account: "old-local@example.invalid", SignedIn: &signed, CheckedAt: &check}
	accounts := []acp.AccountSummary{
		{Account: acp.Account{ID: "local"}, Email: "old-local@example.invalid", SignedIn: &signed, CheckedAt: &check},
		{Account: acp.Account{ID: "isolated"}, Isolated: true, Email: "kept-isolated@example.invalid", SignedIn: &signed, CheckedAt: &check},
	}
	scrubAntigravityLocalIdentity(&status, accounts, "local")
	b, err := json.Marshal(struct {
		acp.Status
		Accounts []acp.AccountSummary `json:"accounts"`
	}{status, accounts})
	if err != nil || strings.Contains(string(b), "old-local@") || !strings.Contains(string(b), "kept-isolated@") ||
		accounts[0].SignedIn != nil || accounts[0].CheckedAt != nil || !status.NeedsAccount {
		t.Fatalf("contradictory consent snapshot: %s %v", b, err)
	}
}

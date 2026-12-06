package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in unsigned-in integration with the actual official CLI. Supply only a
// verified executable, never a real profile. The disk key is synthetic.
func TestRealManagedAccountLoginPrompt(t *testing.T) {
	bin := os.Getenv("BOTSTEAM_TEST_MANAGED_AGY_1520")
	if bin == "" {
		t.Skip("supply verified agy 1.5.20 executable")
	}
	st, e := os.Stat(bin)
	if e != nil {
		t.Fatal(e)
	}
	m := NewManager(t.TempDir())
	vdir := filepath.Join(m.dir, "versions", "1.5.20")
	if e = os.MkdirAll(vdir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.Link(bin, filepath.Join(vdir, "antigravity")); e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(installRecord{Version: "1.5.20", Path: "antigravity", Bytes: st.Size()})
	if e = writeFileAtomic(filepath.Join(m.dir, "active.json"), b); e != nil {
		t.Fatal(e)
	}
	m.pool.openVault = func(dir string) (string, func() error, error) {
		return openVaultWithKey(dir, func(string, bool) ([]byte, error) {
			return []byte("dummy-disk-test-passphrase-not-a-google-credential"), nil
		})
	}
	a, e := m.CreateAccount("Fixture")
	if e != nil {
		t.Fatal(e)
	}
	if e = m.SelectAccount(a.ID); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for round := 0; round < 2; round++ {
		s, e := m.Refresh(ctx)
		if e != nil || s.SignedIn == nil || *s.SignedIn {
			t.Fatalf("round %d signed-out probe failed: %v, %s", round, e, s.CheckError)
		}
		if round == 0 {
			h, _ := m.AccountForAction(a.ID)
			if e = h.StartLogin(); e != nil {
				t.Fatal(e)
			}
			t.Cleanup(h.CancelLogin)
			for {
				l := h.Status().Login
				if l != nil && l.State == "running" && l.Phase == "code" && l.URL != "" {
					break
				}
				if ctx.Err() != nil || (l != nil && l.State != "running") {
					t.Fatal("official sign-in did not offer a code prompt")
				}
				time.Sleep(100 * time.Millisecond)
			}
			h.CancelLogin()
			for h.Status().Running && ctx.Err() == nil {
				time.Sleep(50 * time.Millisecond)
			}
			if l := h.Status().Login; l == nil || l.State != "cancelled" {
				t.Fatal("sign-in did not cancel")
			}
		}
	}
	if s := m.Status(); s.CheckError != "" || s.Running {
		t.Fatal("account did not close cleanly", s.CheckError)
	}
}

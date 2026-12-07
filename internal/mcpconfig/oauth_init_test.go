package mcpconfig

import (
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/safefile"
)

func TestEnsureOAuthStoreCreatesMissingParentsConcurrently(t *testing.T) {
	// Construction through New usually creates the parent already. Independent
	// managers can also encounter this state after the storage was removed.
	path := filepath.Join(t.TempDir(), "missing", "private", "mcp.json")
	m := &Manager{path: path}
	const callers = 32
	start := make(chan struct{})
	results := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			results <- (&Manager{path: path}).EnsureOAuthStore()
		}()
	}
	close(start)
	for range callers {
		if err := <-results; err != nil {
			t.Errorf("concurrent initializer failed: %v", err)
		}
	}
	if err := safefile.CheckPrivateDir(m.OAuthDir()); err != nil {
		t.Fatalf("OAuth directory is not private: %v", err)
	}
	store := m.OAuthStorePath()
	st, err := os.Lstat(store)
	if err != nil || !safefile.PrivateRegular(store, st) {
		t.Fatalf("OAuth file is not private: %v", err)
	}
	if raw, err := os.ReadFile(store); err != nil || string(raw) != "{}" {
		t.Fatalf("initial OAuth store: %q %v", raw, err)
	}
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(store, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureOAuthStore(); err == nil {
		t.Fatal("accepted an invalid entry at the token file path")
	}
}

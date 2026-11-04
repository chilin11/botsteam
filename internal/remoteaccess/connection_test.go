package remoteaccess

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestConnectionAddressValidation(t *testing.T) {
	for input, want := range map[string]string{"": "", " https://BOTS.example.com:443/ ": "https://bots.example.com", "https://bots.example.com:8443": "https://bots.example.com:8443", "https://[::1]:443/": "https://[::1]"} {
		got, err := NormalizePublicURL(input)
		if err != nil || got != want {
			t.Fatalf("normalization: got %q %v", got, err)
		}
	}
	for _, input := range []string{"http://bots.example.com", "https://secret@bots.example.com", "https://bots.example.com/api", "https://bots.example.com?token=secret", "https://bots.example.com#", "https://bots.example.com:0", "https://bots.example.com:65536", "https://bots.example.com\\evil"} {
		if _, err := NormalizePublicURL(input); !errors.Is(err, ErrInvalidPublicURL) {
			t.Fatal("unsafe connection address accepted")
		}
	}
}
func TestConnectionAddressPersistsWithoutRotatingOrRevoking(t *testing.T) {
	file := filepath.Join(t.TempDir(), "access.json")
	m, err := New(file)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	before, err := m.Update(m.View().Revision, &on, false)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an old on-disk configuration, before session_revision existed.
	before.SessionRevision = 0
	m.config = before
	if err = m.persist(before); err != nil {
		t.Fatal(err)
	}
	cookie, identity, err := m.Login("bots.example.com", before.Token)
	if err != nil {
		t.Fatal(err)
	}
	address := "https://BOTS.example.com:443/"
	after, err := m.Configure(before.Revision, nil, &address, false)
	if err != nil || after.PublicURL != "https://bots.example.com" || after.Token != before.Token || after.Enabled != before.Enabled {
		t.Fatalf("address update failed: %v", err)
	}
	select {
	case <-identity.Changed:
		t.Fatal("address metadata revoked live session")
	default:
	}
	if _, ok := m.Authenticate("bots.example.com", cookie, ""); !ok {
		t.Fatal("address metadata invalidated cookie")
	}
	loaded, err := New(file)
	if err != nil || loaded.View() != after {
		t.Fatal("address not persisted", err)
	}
	if _, ok := loaded.Authenticate("bots.example.com", cookie, ""); !ok {
		t.Fatal("old cookie failed after address save and restart")
	}
	if _, err = m.Configure(before.Revision, nil, &address, false); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision accepted")
	}
	invalid := "http://bad.example.com"
	if _, err = m.Configure(after.Revision, nil, &invalid, false); !errors.Is(err, ErrInvalidPublicURL) || m.View() != after {
		t.Fatal("invalid address changed state")
	}
	off := false
	disabled, err := m.Update(after.Revision, &off, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Update(disabled.Revision, &on, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Authenticate("bots.example.com", cookie, ""); ok {
		t.Fatal("old cookie survived disable/enable")
	}
}

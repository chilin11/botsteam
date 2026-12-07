package remoteaccess

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/safefile"
)

func TestRemoteAccessPersistenceAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-access.json")
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	initial := m.View()
	if initial.Enabled || !validToken(initial.Token) {
		t.Fatal("must start disabled with a random Token")
	}
	if info, _ := os.Stat(path); !safefile.PrivateRegular(path, info) {
		t.Fatal("config not private")
	}
	on := true
	view, err := m.Update(initial.Revision, &on, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Update(initial.Revision, &on, false); !errors.Is(err, ErrConflict) {
		t.Fatal("stale update accepted")
	}
	cookie, identity, err := m.Login("bots.example.com", view.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Authenticate("other.example.com", cookie, ""); ok {
		t.Fatal("cookie not host-bound")
	}
	if _, ok := m.Authenticate("bots.example.com", cookie+"0", ""); ok {
		t.Fatal("tampered cookie accepted")
	}
	if _, ok := m.Authenticate("bots.example.com", "", "local-token"); ok {
		t.Fatal("wrong identity accepted")
	}
	loaded, err := New(path)
	if err != nil || loaded.View() != view {
		t.Fatal("config did not survive restart", err)
	}
	if restored, ok := loaded.Authenticate("bots.example.com", cookie, ""); !ok || restored.CSRF != identity.CSRF {
		t.Fatal("valid cookie did not survive restart")
	}
	rotated, err := m.Update(view.Revision, nil, true)
	if err != nil || rotated.Token == view.Token {
		t.Fatal("rotation failed", err)
	}
	select {
	case <-identity.Changed:
	case <-time.After(time.Second):
		t.Fatal("open stream not revoked")
	}
	if _, ok := m.Authenticate("bots.example.com", cookie, view.Token); ok {
		t.Fatal("old credentials survived reset")
	}
	off := false
	if _, err = m.Update(rotated.Revision, &off, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Authenticate("bots.example.com", "", rotated.Token); ok {
		t.Fatal("disabled Token accepted")
	}
}

func TestRemoteAccessRejectsUnsafeOrCorruptConfig(t *testing.T) {
	dir := t.TempDir()
	for _, raw := range []string{`{"enabled":true}`, `{"token":"` + strings.Repeat("private", 4) + `"}`, `{broken`, `{}` + `{}`} {
		path := filepath.Join(dir, "config.json")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(path); err == nil {
			t.Fatal("corrupt config accepted")
		}
	}
	path := filepath.Join(dir, "unsafe.json")
	if err := os.WriteFile(path, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("non-private config accepted")
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := New(link); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestRemoteAccessFailedSaveDoesNotPublish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-access.json")
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	before := m.View()
	m.path = filepath.Join(path, "missing-directory", "config.json")
	on := true
	if _, err := m.Update(before.Revision, &on, true); err == nil {
		t.Fatal("save should fail")
	}
	if m.View() != before {
		t.Fatal("failed save changed live credentials")
	}
}

func TestRemoteAccessLoginRateLimitAndExpiry(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	on := true
	view, err := m.Update(m.View().Revision, &on, false)
	if err != nil {
		t.Fatal(err)
	}
	for range 30 {
		if _, _, err := m.Login("bots.example.com", "wrong"); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	if _, _, err := m.Login("bots.example.com", view.Token); !errors.Is(err, ErrRateLimited) {
		t.Fatal("login limit missing", err)
	}
	m.failureWindow = time.Now().Add(-time.Minute)
	if _, _, err := m.Login("bots.example.com", view.Token); err != nil {
		t.Fatal("login did not recover", err)
	}
	payload := "1." + "2" + ".1." + randomSecret()
	cookie := payload + "." + sign(view.Token, "session", "bots.example.com", payload)
	if _, ok := m.Authenticate("bots.example.com", cookie, ""); ok {
		t.Fatal("expired cookie accepted")
	}
}

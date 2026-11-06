package remotessh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestPrivateKeySignerDistinguishesVaultAndKeyFailures(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := ssh.MarshalPrivateKey(key, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := ssh.MarshalPrivateKeyWithPassphrase(key, "fixture", []byte("fixture-passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	unavailable := errors.New("fixture vault unavailable")
	for _, tc := range []struct {
		name       string
		data       []byte
		pass       string
		readErr    error
		wantLookup bool
		wantError  string
	}{
		{"plain skips vault", pem.EncodeToMemory(plain), "stale-passphrase", unavailable, false, ""},
		{"invalid skips vault", []byte("not a key"), "", unavailable, false, "format is invalid"},
		{"encrypted vault unavailable", pem.EncodeToMemory(locked), "", unavailable, true, unavailable.Error()},
		{"encrypted missing passphrase", pem.EncodeToMemory(locked), "", nil, true, "passphrase is missing"},
		{"encrypted wrong passphrase", pem.EncodeToMemory(locked), "wrong", nil, true, "passphrase rejected"},
		{"encrypted saved passphrase", pem.EncodeToMemory(locked), "fixture-passphrase", nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := false
			signer, err := privateKeySigner(tc.data, func() (string, error) {
				lookup = true
				return tc.pass, tc.readErr
			})
			if lookup != tc.wantLookup {
				t.Fatalf("vault lookup = %v", lookup)
			}
			if tc.wantError == "" {
				if err != nil || signer == nil {
					t.Fatalf("signer: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected %q, got %v", tc.wantError, err)
			}
			if tc.readErr != nil && tc.wantLookup && !errors.Is(err, tc.readErr) {
				t.Fatal("vault error was swallowed")
			}
		})
	}
}

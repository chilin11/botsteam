//go:build linux || darwin

package api

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
)

func TestAppClientKeyPreservesExistingIdentityAndRequiresVault(t *testing.T) {
	for _, kind := range []string{"locked", "invalid", "plain", "new"} {
		t.Run(kind, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			svc, err := NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts")})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Manager.Close()
			srv := &Server{services: Services{Remote: svc}}
			profile := remotessh.Profile{ID: "ssh_fixture", Hostname: "fixture.invalid", Port: 22, User: "fixture"}
			keyDir := filepath.Join(dir, "keys")
			path, _ := remotessh.ClientKeyPath(keyDir, profile.ID)
			if kind == "locked" || kind == "plain" {
				var pass []byte
				if kind == "locked" {
					pass = []byte("fixture-passphrase")
				}
				if _, err = remotessh.CreateClientKey(keyDir, profile.ID, pass); err != nil {
					t.Fatal(err)
				}
			} else if kind == "invalid" {
				if err = os.Mkdir(keyDir, 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, []byte("invalid original identity"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(path)
			key, pass, err := srv.appClientKey(context.Background(), profile, "SHA256:fixture", profile.ID)
			defer clear(pass)
			if kind == "plain" {
				if err != nil || key.Encrypted || len(pass) != 0 {
					t.Fatalf("plain key: %+v %v", key, err)
				}
			} else if err == nil {
				t.Fatal("vault unavailable or invalid key was ignored")
			}
			if (kind == "locked" || kind == "new") && !errors.Is(err, credentialhost.ErrUnavailable) {
				t.Fatalf("missing storage error: %v", err)
			}
			after, readErr := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("existing identity was replaced")
			}
			if kind == "new" && !errors.Is(readErr, os.ErrNotExist) {
				t.Fatal("created an unencrypted fallback key")
			}
		})
	}
}
